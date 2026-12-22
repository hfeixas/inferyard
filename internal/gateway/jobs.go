package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/hfeixas/inferyard/internal/translate"
)

// job is one API of the gateway: where it is asked for, the kind of model that does it, and how its messages look.
type job struct {
	paths []string // the first is where servers are asked
	kind  string
	form  bool // the request is a form with a file in it
	media bool // it is about sound or pictures: an answer may take minutes, and is passed on as it is
}

var jobs = map[string]job{
	"chat":          {paths: []string{"/v1/chat/completions"}, kind: "chat"},
	"completions":   {paths: []string{"/v1/completions"}, kind: "chat"},
	"messages":      {paths: []string{"/v1/messages"}, kind: "chat"},
	"responses":     {paths: []string{"/v1/responses"}, kind: "chat"},
	"embeddings":    {paths: []string{"/v1/embeddings"}, kind: "embedding"},
	"rerank":        {paths: []string{"/v1/rerank", "/v2/rerank", "/rerank"}, kind: "rerank"},
	"speech":        {paths: []string{"/v1/audio/speech"}, kind: "speech", media: true},
	"transcription": {paths: []string{"/v1/audio/transcriptions"}, kind: "transcription", form: true, media: true},
	"translation":   {paths: []string{"/v1/audio/translations"}, kind: "transcription", form: true, media: true},
	"image":         {paths: []string{"/v1/images/generations"}, kind: "image", media: true},
	"image-edit":    {paths: []string{"/v1/images/edits"}, kind: "image", form: true, media: true},
}

// apiAt is the API an address belongs to, if any.
func apiAt(path string) string {
	for api, j := range jobs {
		if slices.Contains(j.paths, path) {
			return api
		}
	}
	return ""
}

// mediaPatience is how long a server may work on sound or a picture before its silence is odd.
const mediaPatience = 10 * time.Minute

// uses are the kinds of model, as said in a sentence.
var uses = map[string]string{"chat": "chat", "embedding": "embeddings", "rerank": "reranking", "speech": "speech", "transcription": "transcription", "image": "images", "other": "other work"}

func canServe(api string, b backend) bool {
	switch api {
	case "embeddings", "rerank": // engines answer the address for chat models too, and then refuse
		return b.model.Kind == jobs[api].kind
	case "messages", "responses":
		return slices.Contains(b.server.APIs, api) || (slices.Contains(b.server.APIs, "chat") && b.model.Kind == "chat")
	case "completions":
		return slices.Contains(b.server.APIs, "chat")
	case "chat":
		return slices.Contains(b.server.APIs, api)
	}
	// Some chat models hear and draw, and few engines say so. One that can't says there is no such address.
	return b.model.Kind == jobs[api].kind || b.model.Kind == "chat" || b.model.Kind == "other"
}

// fit leaves the servers that can do a job, those made for it first.
func fit(api string, order []backend) []backend {
	order = slices.DeleteFunc(order, func(b backend) bool { return !canServe(api, b) })
	if j := jobs[api]; j.media {
		slices.SortStableFunc(order, func(a, b backend) int {
			return bit(a.model.Kind != j.kind) - bit(b.model.Kind != j.kind)
		})
	}
	return order
}

func bit(b bool) int {
	if b {
		return 1
	}
	return 0
}

// notFor says that a model is there and does something else.
func (g *Gateway) notFor(api, name string, b backend) string {
	want := jobs[api].kind
	said := fmt.Sprintf("%s is a model for %s, so it can't be used for %s.", b.model.ID, uses[b.model.Kind], uses[want])
	if b.model.Kind == want {
		said = fmt.Sprintf("The server of %s on %s doesn't have this API.", b.model.ID, b.name)
	}
	if _, auto := autoKind(name); auto {
		said = fmt.Sprintf("%q picks among chat models. For %s, ask for a model by its name.", name, uses[want])
	}
	var have []string
	for _, o := range g.fleet.backends() {
		if o.model.Kind == want && canServe(api, o) && !slices.Contains(have, o.model.ID) {
			have = append(have, o.model.ID)
		}
	}
	if len(have) > 0 {
		said += " There is: " + listed(have) + "."
	}
	return said
}

// needFor is what a request asks of a model, whatever its API.
func needFor(api string, top map[string]json.RawMessage, size int) need {
	j := jobs[api]
	if j.kind == "chat" {
		return needOf(top, size)
	}
	n := need{kind: j.kind, answer: 1} // no model here writes at length
	switch {
	case j.form: // its text, and the file at about 1,600 bytes for a token of sound
		text := 0
		for _, v := range top {
			text += len(v)
		}
		n.prompt = text/4 + max(0, size-text)/1600
	default:
		n.prompt = size / 4
	}
	if j.kind == "image" {
		n.answer = 1600 * count(top["n"])
	} else if j.kind == "transcription" {
		n.answer = n.prompt
	}
	n.tokens = n.prompt + n.answer
	return n
}

func count(raw json.RawMessage) int {
	var n int
	json.Unmarshal(bytes.Trim(raw, `"`), &n)
	return min(max(n, 1), 100)
}

// Forms ------------------------------------------------------------------------------------------------------------------

// fields reads the short values of a form, as if the request had been JSON. Its files are left where they are.
func fields(contentType string, body []byte) (map[string]json.RawMessage, error) {
	top := map[string]json.RawMessage{}
	err := parts(contentType, body, func(p *multipart.Part) error {
		if p.FileName() != "" || p.FormName() == "" {
			return nil
		}
		text, err := io.ReadAll(io.LimitReader(p, 1<<20))
		if err != nil {
			return err
		}
		if s := string(text); s == "true" || s == "false" {
			top[p.FormName()] = text
		} else {
			top[p.FormName()], _ = json.Marshal(s)
		}
		return nil
	})
	return top, err
}

func parts(contentType string, body []byte, each func(*multipart.Part) error) error {
	kind, params, err := mime.ParseMediaType(contentType)
	if err != nil || kind != "multipart/form-data" || params["boundary"] == "" {
		return errors.New("not a form")
	}
	for form := multipart.NewReader(bytes.NewReader(body), params["boundary"]); ; {
		p, err := form.NextRawPart()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err == nil {
			err = each(p)
		}
		if err != nil {
			return err
		}
	}
}

// remodel is a form that asks for another model, and is otherwise the same to the byte.
func remodel(contentType string, body []byte, model string) ([]byte, error) {
	_, params, _ := mime.ParseMediaType(contentType)
	var out bytes.Buffer
	out.Grow(len(body) + 256)
	to := multipart.NewWriter(&out)
	if err := to.SetBoundary(params["boundary"]); err != nil {
		return nil, err
	}
	err := parts(contentType, body, func(p *multipart.Part) error {
		w, err := to.CreatePart(p.Header)
		if err != nil {
			return err
		}
		if p.FormName() == "model" && p.FileName() == "" {
			_, err = io.WriteString(w, model)
			return err
		}
		_, err = io.Copy(w, p)
		return err
	})
	if err == nil {
		err = to.Close()
	}
	return out.Bytes(), err
}

// carry passes on an answer that isn't text as it comes.
func (x *exchange) carry(a *attempt) {
	defer a.raw.Close()
	if n := a.header.Get("Content-Length"); n != "" && !x.committed {
		x.w.Header().Set("Content-Length", n)
	}
	x.commit(first(a.header.Get("Content-Type"), "application/octet-stream"))
	buf, heard := make([]byte, 64<<10), time.Now()
	for {
		n, err := a.raw.Read(buf)
		if n > 0 {
			if x.rec.FirstMs == 0 {
				x.rec.FirstMs = max(1, int(time.Since(x.started).Milliseconds()))
			}
			if time.Since(heard) > time.Second {
				heard = time.Now()
				x.g.health.hear(a.b.place)
			}
			x.w.Write(buf[:n])
			x.flush()
		}
		switch {
		case errors.Is(err, io.EOF):
			return
		case x.r.Context().Err() != nil:
			x.rec.Status, x.rec.Error = 499, "The client went away."
			return
		case err != nil: // half a recording must not pass for a whole one, and there is no way to say so inside it
			x.rec.Status, x.rec.Error, x.broken = 502, "The model stopped in the middle of its answer.", true
			return
		}
	}
}

// Counting tokens --------------------------------------------------------------------------------------------------------

// scales is how many tokens a model really makes of what looks like one, learned from its answers.
type scales struct {
	mu      sync.Mutex
	of      map[string]float64
	cannot  map[string]bool // servers that don't count, by model, place and version
	timeout time.Duration
}

func newScales() *scales {
	return &scales{of: map[string]float64{}, cannot: map[string]bool{}, timeout: 5 * time.Second}
}

func (s *scales) learn(model string, guess, real int) {
	if guess < 300 || real < 300 { // short ones say more about the chat template than about the text
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ratio := family(model), min(max(float64(real)/float64(guess), 0.25), 4)
	if was := s.of[k]; was > 0 {
		ratio = was*0.7 + ratio*0.3
	}
	s.of[k] = ratio
}

func (s *scales) guess(model string, tokens int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.of[family(model)]; r > 0 {
		return int(float64(tokens) * r)
	}
	return tokens
}

// count says how many tokens a request has. The server it would go to is asked, if it can count. Otherwise it is a guess,
// from how many tokens that model has made of other requests. Clients only plan by it, so it is never an error.
func (g *Gateway) count(w http.ResponseWriter, r *http.Request) {
	client, wrong := g.client(r)
	if wrong != "" {
		g.refuse(w, "messages", 401, wrong)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mostBody))
	if err != nil {
		g.refuse(w, "messages", 413, "The request is too large.")
		return
	}
	var top map[string]json.RawMessage
	var name string
	json.Unmarshal(body, &top)
	json.Unmarshal(top["model"], &name)
	needs := sync.OnceValue(func() need { return needOf(top, len(body)) })
	tokens := needs().prompt
	if name != "" && client.may(name, g.fleet.backends()) {
		order, _ := g.fleet.route(name, conversationOf(client.ID+" "+name, opening(top)...), needs)
		if order = fit("messages", order); len(order) > 0 {
			if n := g.askCount(r.Context(), order[0], top); n > 0 {
				w.Header().Set("X-Inferyard-Model", order[0].model.ID)
				reply(w, map[string]int{"input_tokens": n})
				return
			}
			tokens = g.scales.guess(order[0].model.ID, tokens)
		}
	}
	reply(w, map[string]int{"input_tokens": max(1, tokens)})
}

// askCount has a server count, or returns 0.
func (g *Gateway) askCount(ctx context.Context, b backend, top map[string]json.RawMessage) int {
	id := b.key() + " " + b.server.Engine + " " + b.server.Version
	g.scales.mu.Lock()
	cannot := g.scales.cannot[id]
	g.scales.mu.Unlock()
	if cannot || b.cloud() || !slices.Contains(b.server.APIs, "messages") || g.health.resting(b.key()) != "" {
		return 0
	}
	top["model"], _ = json.Marshal(b.model.ID)
	body, _ := json.Marshal(top)
	ctx, cancel := context.WithTimeout(ctx, g.scales.timeout)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("http://machine/s/%d/v1/messages/count_tokens", b.port), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Anthropic-Version", "2023-06-01")
	res, err := b.transport.RoundTrip(req)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	if res.StatusCode == 404 || res.StatusCode == 405 || res.StatusCode == 501 {
		g.scales.mu.Lock()
		g.scales.cannot[id] = true
		g.scales.mu.Unlock()
	}
	var said struct {
		Tokens int `json:"input_tokens"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&said) != nil {
		return 0
	}
	return said.Tokens
}

// address is where a server is asked: in the client's own API, or in the one its request was turned into.
func (x *exchange) address(a *attempt) string {
	switch {
	case a.native:
		return jobs[x.api].paths[0]
	case x.api == "rerank":
		return translate.TEIPath
	}
	return jobs["chat"].paths[0]
}

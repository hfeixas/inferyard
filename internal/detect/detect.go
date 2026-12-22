package detect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// State says whether a server can be used now.
type State string

const (
	Ready   State = "ready"
	Loading State = "loading"
	// NeedsKey: it is a model server, and turned us away for want of a key.
	NeedsKey State = "needs-key"
	// Failing: it lists models but does not answer for them, such as a proxy whose engine has gone.
	Failing State = "failing"
)

// Model is one model a server offers.
type Model struct {
	ID      string `json:"id"`
	Context int    `json:"context,omitempty"`
	// Loaded is false for a model that is only on disk (Ollama, LM Studio) and would have to load first.
	Loaded bool `json:"loaded"`
	Vision bool `json:"vision,omitempty"`
	// Kind is what it is for: "chat", "embedding", "rerank", "image", "speech", "transcription" or "other".
	Kind string `json:"kind"`
	// Only is the one API this model answers in, when that isn't what its server's others do.
	Only string `json:"only,omitempty"`
	// Made is the day a cloud's model came out and Ends the one on which it stops, in seconds since 1970, where its list says.
	Made int64 `json:"made,omitempty"`
	Ends int64 `json:"ends,omitempty"`
	// Price is what its server says it costs.
	Price *Price `json:"price,omitempty"`
}

// Load is how busy a server is, as it says itself. Slots is 0 when it doesn't say.
type Load struct {
	Slots   int `json:"slots,omitempty"`
	Running int `json:"running"`
	Waiting int `json:"waiting"`
	// Work stands for the engine's own counts of tokens: when it changes, the engine is doing something. When it doesn't,
	// that says nothing. Engines don't count a prompt until they have read it.
	Work uint32 `json:"work,omitempty"`
}

// Test is the last test request a server answered.
type Test struct {
	Model string `json:"model"`
	Ago   int    `json:"ago"` // seconds
}

// Server is an inference server found on this machine.
type Server struct {
	Port    int     `json:"port"`
	Engine  string  `json:"engine"`
	Version string  `json:"version,omitempty"`
	State   State   `json:"state"`
	Why     string  `json:"why,omitempty"`
	Models  []Model `json:"models"`
	Load    *Load   `json:"load,omitempty"`
	Tested  *Test   `json:"tested,omitempty"`
	// APIs it answers natively: "chat" (OpenAI's), "messages" (Anthropic's), "responses".
	APIs []string `json:"apis"`
	// Front is the port of the engine this server only passes requests on to, so its capacity isn't counted twice.
	Front int `json:"front,omitempty"`
	// Cloud: it offers so many models that it must be a proxy to a cloud, so it is never shared unless asked.
	Cloud bool `json:"cloud,omitempty"`

	Base string `json:"-"`
	Key  string `json:"-"`
	// bare: its addresses don't begin with /v1.
	bare bool
	// args its process was started with.
	args []string
	// asked: how busy it is comes from its engine's own address, not from its metrics.
	asked bool
	// own: its process is the engine itself, not something answering in its words.
	own bool
	pid int
	// mute: it listens and didn't answer in time.
	mute bool
	// status it answered with when asked for its models. Zero: it didn't, or not in HTTP.
	status int
}

// URL is where a server answers an address of the API, such as /v1/models.
func (s *Server) URL(path string) string {
	if s.bare {
		path = strings.TrimPrefix(path, "/v1")
	}
	return s.Base + path
}

// Mute says that a server known from before listens and answers nothing: some do so for as long as they work.
func (s Server) Mute() bool { return s.mute }

// cloudAt is how many models make a server a proxy to a cloud, unless its engine keeps many on disk.
const cloudAt = 25

var client = &http.Client{
	Timeout: 4 * time.Second,
	Transport: &http.Transport{
		Proxy: nil, DisableKeepAlives: true,
		DialContext: (&net.Dialer{Timeout: time.Second}).DialContext,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// markFronts finds the proxies: a server whose process isn't an engine, offering just what an engine here offers.
func markFronts(all []Server) {
	for i := range all {
		for j := range all {
			if !all[i].own && all[j].own && all[i].Engine == all[j].Engine && len(all[i].Models) > 0 && slices.Equal(ids(all[i]), ids(all[j])) {
				all[i].Front = all[j].Port
			}
		}
	}
}

func ids(s Server) []string {
	out := make([]string, len(s.Models))
	for i, m := range s.Models {
		out[i] = m.ID
	}
	sort.Strings(out)
	return out
}

type reply struct {
	status int
	header http.Header
	body   []byte
	late   bool // nothing came in time
}

func get(ctx context.Context, url, key string) (reply, bool) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return reply{}, false
	}
	Sign(req.Header, key)
	res, err := client.Do(req)
	if err != nil {
		var slow net.Error
		return reply{late: errors.As(err, &slow) && slow.Timeout()}, false
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	return reply{status: res.StatusCode, header: res.Header, body: body}, true
}

func (r reply) json(v any) bool { return r.status == 200 && json.Unmarshal(r.body, v) == nil }

// listed is a list of models, with every field that some engine adds to say more.
type listed struct {
	Data []struct {
		ID               string   `json:"id"`
		OwnedBy          string   `json:"owned_by"`
		MaxModelLen      int      `json:"max_model_len"`
		ContextLength    int      `json:"context_length"`
		ContextWindow    int      `json:"context_window"`
		MaxContextWindow int      `json:"max_context_window"`
		MaxInput         int      `json:"max_input_tokens"`
		MaxContext       int      `json:"max_context_length"`
		InputTypes       []string `json:"input_types"`
		Architecture     struct {
			Input []string `json:"input_modalities"`
		} `json:"architecture"`
		Meta struct {
			Ctx      int `json:"n_ctx"`
			CtxTrain int `json:"n_ctx_train"`
		} `json:"meta"`
		Status struct {
			Value string `json:"value"`
		} `json:"status"`
		Loaded       *bool    `json:"loaded"`
		Type         string   `json:"model_type"`
		Sort         string   `json:"type"`
		Task         string   `json:"task"`
		Labels       []string `json:"labels"`
		Capabilities can      `json:"capabilities"`
		Lifecycle    string   `json:"lifecycle_status"`
		Pricing      *said    `json:"pricing"`
		Created      day      `json:"created"`
		CreatedAt    day      `json:"created_at"`
		Expires      day      `json:"expiration_date"`
		Deprecation  struct {
			Inference day `json:"inference"`
		} `json:"deprecation"`
	} `json:"data"`
}

// day is a moment in seconds since 1970, which lists give as a number or as a date.
type day int64

func (d *day) UnmarshalJSON(data []byte) error {
	var n float64
	var s string
	if json.Unmarshal(data, &n) == nil && n > 0 && n < 1e11 {
		*d = day(n)
	} else if json.Unmarshal(data, &s) == nil {
		for _, form := range []string{time.DateOnly, time.RFC3339} {
			if t, err := time.Parse(form, s); err == nil && t.Unix() > 0 {
				*d = day(t.Unix())
			}
		}
	}
	return nil // an odd one says nothing
}

// can is what a model can do: a list of words, or an object of yes and no.
type can map[string]bool

func (c *can) UnmarshalJSON(data []byte) error {
	var words []string
	if json.Unmarshal(data, &words) == nil {
		*c = can{}
		for _, w := range words {
			(*c)[strings.ToLower(w)] = true
		}
		return nil
	}
	var said map[string]any
	if json.Unmarshal(data, &said) == nil {
		*c = can{}
		for w, v := range said {
			if more, ok := v.(map[string]any); ok && more["supported"] != nil { // as Anthropic says it
				v = more["supported"]
			}
			yes, isBool := v.(bool)
			(*c)[strings.ToLower(w)] = yes || !isBool && v != nil
		}
	}
	return nil // an odd one says nothing
}

// azure tells the list that Azure's OpenAI address gives, which is the same whatever stands in front of it.
func (l listed) azure() bool {
	if len(l.Data) == 0 {
		return false
	}
	_, says := l.Data[0].Capabilities["chat_completion"]
	return says && l.Data[0].Lifecycle != ""
}

// list reads a list of models. Engines give some fields different types, and one that isn't as expected is left out
// rather than the server with it.
func (r reply) list(v *listed) bool {
	err := json.Unmarshal(r.body, v)
	var odd *json.UnmarshalTypeError
	return r.status == 200 && (err == nil || errors.As(err, &odd)) && v.Data != nil
}

func (s *Server) models(list listed) (owner string) {
	twice := map[string]bool{}
	for _, m := range list.Data {
		if m.ID == "" || twice[m.ID] {
			continue
		}
		twice[m.ID] = true
		owner = first(m.OwnedBy, owner)
		x := Model{ID: m.ID, Loaded: true, Context: first(m.MaxModelLen, m.ContextLength, m.ContextWindow, m.MaxContextWindow, m.MaxInput, m.MaxContext, m.Meta.Ctx, m.Meta.CtxTrain)}
		if m.Status.Value != "" {
			x.Loaded = m.Status.Value == "loaded"
		} else if m.Loaded != nil {
			x.Loaded = *m.Loaded
		}
		x.Vision = slices.Contains(m.InputTypes, "image") || slices.Contains(m.Architecture.Input, "image") || slices.Contains(m.Labels, "vision") || strings.EqualFold(m.Type, "vlm") || m.Capabilities["vision"] || m.Capabilities["image_input"]
		for _, word := range slices.Concat([]string{m.Type, m.Sort, m.Task}, m.Labels) {
			x.Kind = first(x.Kind, kinds[strings.ToLower(word)])
		}
		for _, word := range slices.Sorted(maps.Keys(m.Capabilities)) {
			if m.Capabilities[word] {
				x.Kind = first(x.Kind, kinds[word])
			}
		}
		x.Kind = first(x.Kind, KindOf(m.ID))
		for _, word := range []string{"chat_completion", "completion_chat"} { // Azure's word, and Mistral's
			if chats, says := m.Capabilities[word]; says && !chats && x.Kind == "chat" {
				x.Kind = "other"
			}
		}
		x.Price = m.Pricing.price()
		x.Made, x.Ends = int64(first(m.CreatedAt, m.Created)), int64(first(m.Expires, m.Deprecation.Inference))
		s.Models = append(s.Models, x)
	}
	return owner
}

// Look asks one port what it is. ok is false when it isn't an inference server.
func Look(ctx context.Context, l Listener, key string) (Server, bool) {
	s := Server{Port: l.Port, Base: "http://" + net.JoinHostPort(l.Host, strconv.Itoa(l.Port)), Key: key, State: Ready, Models: []Model{}, APIs: []string{"chat"}, args: l.Args}
	byProcess := engineOf(l.Exe, l.Args)
	s.own, s.pid = byProcess != "", l.PID
	r, ok := get(ctx, s.URL("/v1/models"), key)
	if !ok {
		s.mute = r.late && ctx.Err() == nil
		return s, false
	}
	s.status = r.status
	if strings.HasPrefix(r.header.Get("Server"), "Inferyard") { // another gateway offers what is offered already
		return s, false
	}
	switch {
	case r.status == 401 || r.status == 403:
		// Plenty of things turn strangers away. It counts as a model server only when its process or its answer says so.
		s.Engine = first(byProcess, engineOf(r.header.Get("Server"), nil))
		if s.Engine == "" && refusedLikeAModel(r) {
			s.Engine = Unknown
		}
		if s.Engine == "" {
			return s, false
		}
		s.State, s.Why = NeedsKey, fmt.Sprintf("It wants an API key. Save the key in a file there and start the agent with --server-key %d=FILE.", l.Port)
		if key != "" {
			s.Why = fmt.Sprintf("It didn't take the key given with --server-key %d.", l.Port)
		}
		return s, true
	case r.status == 503 && byProcess != "":
		s.Engine, s.State, s.Why = byProcess, Loading, "It is still loading."
		return s, true
	}
	var list listed
	if !r.list(&list) {
		if r.status != 404 || l.briefly {
			return s, false
		}
		if r, ok = elsewhere(ctx, &s); !ok {
			return s, false
		}
		if s.Engine == "" {
			r.list(&list)
		}
	}
	owner := byOwner(s.models(list))
	s.Engine = first(byProcess, s.Engine)
	if s.Engine == "" && list.azure() { // it can't say how busy it is, and each question goes all the way to Azure
		s.Engine, s.Cloud = "azure", true
		return s, true
	}
	from := ""
	if e := known(first(s.Engine, owner)); e == nil || !e.spent {
		metrics, _ := get(ctx, s.URL("/metrics"), key)
		from, s.Load = metricsOf(metrics)
	}
	s.Engine = first(s.Engine, from, owner, engineOf(r.header.Get("Server"), nil))
	if e := known(s.Engine); e != nil {
		s.APIs = append(s.APIs, e.apis...)
		if s.Load == nil && e.load != nil {
			s.Load = e.load(ctx, &s)
			s.asked = s.Load != nil
		}
		if e.ask != nil {
			e.ask(ctx, &s)
		}
	} else if ollama(ctx, &s); s.Engine == "" { // these two say so nowhere but in answers of their own
		lmstudio(ctx, &s)
	}
	s.Engine = first(s.Engine, Unknown)
	if e := known(s.Engine); (e == nil || !e.shelf) && len(s.Models) >= cloudAt {
		s.Cloud = true
	}
	s.dated()
	return s, true
}

// dated keeps the days on which models came out only where they tell one from another. Most servers say that all of theirs
// are from this moment, or from one day long ago.
func (s *Server) dated() {
	least, most := int64(math.MaxInt64), int64(0)
	for _, m := range s.Models {
		if m.Made > 0 {
			least, most = min(least, m.Made), max(most, m.Made)
		}
	}
	if s.Cloud && most-least > 24*60*60 {
		return
	}
	for i := range s.Models {
		s.Models[i].Made = 0
	}
}

// refusedLikeAModel says whether a refusal has the shape the OpenAI API gives its errors.
func refusedLikeAModel(r reply) bool {
	var body struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	return json.Unmarshal(r.body, &body) == nil && body.Error.Message != "" && body.Error.Type != ""
}

// engineOf reads the engine from a process. Only the program and what it was told to run are looked at, so a model's
// folder or a flag's value never names the engine.
func engineOf(exe string, args []string) string {
	say, told := []string{filepath.Base(exe), exe}, filepath.Base(exe)
	for i, a := range args {
		if i >= 3 || (strings.HasPrefix(a, "-") && a != "-m") {
			break
		}
		say, told = append(say, a), told+" "+a
	}
	for _, text := range append(say, told) {
		text = strings.ToLower(text)
		for _, e := range engines {
			for _, word := range e.words {
				if hasWord(text, word) {
					return e.id
				}
			}
		}
	}
	return ""
}

// hasWord says whether text has word in it, not as a part of a longer one: exo isn't in exodus.
func hasWord(text, word string) bool {
	letter := func(b byte) bool { return b >= 'a' && b <= 'z' }
	for from := 0; ; {
		i := strings.Index(text[from:], word)
		if i < 0 {
			return false
		}
		i += from
		if end := i + len(word); (i == 0 || !letter(text[i-1])) && (end == len(text) || !letter(text[end])) {
			return true
		}
		from = i + 1
	}
}

// names tell what a model is for when its server doesn't say.
var names = []struct {
	kind string
	like *regexp.Regexp
}{
	{"rerank", regexp.MustCompile(`(?i)(^|[-_/.:])rerank(er)?([-_/.:]|$)`)},
	{"embedding", regexp.MustCompile(`(?i)(^|[-_/.:])(embed(ding)?s?|bge|e5|gte|minilm)([-_/.:]|$)`)},
	{"transcription", regexp.MustCompile(`(?i)(^|[-_/.:])(whisper|parakeet|transcribe)([-_/.:]|$)`)},
	{"speech", regexp.MustCompile(`(?i)(^|[-_/.:])(tts|kokoro)([-_/.:]|$)`)},
	{"image", regexp.MustCompile(`(?i)(^|[-_/.:])(gpt-image|dall-e|flux|sdxl|stable-diffusion)([-_/.:]|$)`)},
	{"other", regexp.MustCompile(`(?i)(^|[-_/.:])(realtime|live|sora|ocr|parse)([-_/.:]|$)`)},
}

// KindOf tells what a model is for by its name.
func KindOf(id string) string {
	for _, n := range names {
		if n.like.MatchString(id) {
			return n.kind
		}
	}
	return "chat"
}

func first[T comparable](values ...T) T {
	var zero T
	for _, v := range values {
		if v != zero {
			return v
		}
	}
	return zero
}

package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hfeixas/inferyard/internal/translate"
)

// quietFor is how long a stream may say nothing before we tell the client we are still here. A large prompt can take
// many minutes to read; nothing between here and the client should take that for a dead connection.
var quietFor = 15 * time.Second

const mostBody = 256 << 20

var pathOf = map[string]string{"chat": "/v1/chat/completions", "completions": "/v1/completions", "messages": "/v1/messages", "responses": "/v1/responses", "embeddings": "/v1/embeddings"}

// keyOf is the key a request carries, however its client sends one.
func keyOf(r *http.Request) string {
	if k := r.Header.Get("X-Api-Key"); k != "" {
		return k
	}
	kind, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if strings.EqualFold(kind, "bearer") {
		return strings.TrimSpace(key)
	}
	return ""
}

func (g *Gateway) refuse(w http.ResponseWriter, api string, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	text, _ := json.Marshal(map[string]any{"error": map[string]string{"message": message}})
	w.Write(translate.Error(api, status, text))
}

// tag is a client's own label for a request, kept short and plain.
func tag(r *http.Request, name string) string {
	v := strings.TrimSpace(r.Header.Get("X-Inferyard-" + name))
	return string([]rune(v)[:min(len([]rune(v)), 120)])
}

// ask serves one request for a model, in the client's API.
func (g *Gateway) ask(api string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		client, ok := g.store.Client(keyOf(r))
		if !ok {
			g.refuse(w, api, 401, "This gateway doesn't know that key. Make one on its Connect page.")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mostBody))
		if err != nil {
			g.refuse(w, api, 413, "The request is too large.")
			return
		}
		var top map[string]json.RawMessage
		if json.Unmarshal(body, &top) != nil {
			g.refuse(w, api, 400, "The request isn't JSON.")
			return
		}
		var name string
		var stream bool
		json.Unmarshal(top["model"], &name)
		json.Unmarshal(top["stream"], &stream)
		if name == "" {
			g.refuse(w, api, 400, "The request names no model.")
			return
		}
		rec := Record{At: time.Now().UTC(), Client: client.Name, Asked: name, Run: tag(r, "Run"), Task: tag(r, "Task"), Agent: tag(r, "Agent")}
		nobody := func(short, message string) { // counted too, so a tool with a wrong name in its settings can be seen
			g.refuse(w, api, 404, message)
			rec.Status, rec.Error = 404, short
			g.ledger.add(rec)
			g.events.say("request", rec)
		}
		conversation := conversationOf(client.ID, opening(top)...)
		order, _ := g.fleet.route(name, conversation)
		order = slices.DeleteFunc(order, func(b backend) bool { return !canServe(api, b) })
		if not := leftOut(r); len(not) > 0 && len(order) > 0 {
			only := order[0].model.ID
			order = slices.DeleteFunc(order, func(b backend) bool { return not[family(b.model.ID)] })
			if len(order) == 0 {
				said := fmt.Sprintf("%q can only go to %s right now, and the request leaves that model out (X-Inferyard-Not).", name, only)
				nobody(said, said)
				return
			}
		}
		if len(order) == 0 {
			nobody(fmt.Sprintf("Nothing is serving %q.", name), g.notHere(name))
			return
		}
		x := &exchange{g: g, w: w, r: r, api: api, name: name, top: top, body: translate.OwnIDs(body), mark: translate.NewMark(), stream: stream, rec: &rec, started: time.Now()}
		for i, b := range order {
			rec.Tries = i
			if x.try(b, i == len(order)-1) {
				if rec.Error == "" && rec.Status == 200 {
					g.fleet.settle(conversation, b.place)
				}
				break
			}
		}
		rec.Ms = int(time.Since(x.started).Milliseconds())
		g.ledger.add(rec)
		g.events.say("request", rec)
	}
}

// leftOut are the models a request wants none of: a second opinion shouldn't come from the model that had the first.
func leftOut(r *http.Request) map[string]bool {
	out := map[string]bool{}
	for _, line := range r.Header.Values("X-Inferyard-Not") {
		for _, id := range strings.Split(line, ",") {
			if id = strings.TrimSpace(id); id != "" {
				out[family(id)] = true
			}
		}
	}
	return out
}

// opening is how a conversation starts: its system prompt and first two messages, which later turns repeat. A client that
// names the conversation itself, as Codex does, is taken at its word.
func opening(top map[string]json.RawMessage) [][]byte {
	if key := top["prompt_cache_key"]; len(key) > 4 {
		return [][]byte{key}
	}
	out := [][]byte{top["system"]}
	var messages []json.RawMessage
	raw := top["messages"]
	if len(raw) == 0 {
		raw = top["input"]
	}
	if json.Unmarshal(raw, &messages) == nil && len(messages) > 0 {
		out = append(out, messages[0])
		var first struct{ Role string }
		if json.Unmarshal(messages[0], &first); (first.Role == "system" || first.Role == "developer") && len(messages) > 1 {
			out = append(out, messages[1])
		}
	}
	return out
}

func canServe(api string, b backend) bool {
	switch api {
	case "embeddings":
		return b.model.Kind == "embedding" // engines answer the address for chat models too, and then refuse

	case "messages", "responses":
		return slices.Contains(b.server.APIs, api) || (slices.Contains(b.server.APIs, "chat") && b.model.Kind == "chat")
	case "completions":
		return slices.Contains(b.server.APIs, "chat")
	}
	return slices.Contains(b.server.APIs, api)
}

func (g *Gateway) notHere(name string) string {
	var have []string
	for _, a := range g.store.Aliases() {
		have = append(have, a.Name)
	}
	for _, b := range g.fleet.backends() {
		if !slices.Contains(have, b.model.ID) {
			have = append(have, b.model.ID)
		}
	}
	if len(have) == 0 {
		return fmt.Sprintf("Nothing is serving %q, and no machine is offering a model right now.", name)
	}
	more := ""
	if len(have) > 12 {
		more = fmt.Sprintf(" and %d more", len(have)-12)
		have = have[:12]
	}
	return fmt.Sprintf("Nothing is serving %q right now. There is: %s%s.", name, strings.Join(have, ", "), more)
}

// exchange is one request and its answer.
type exchange struct {
	g         *Gateway
	w         http.ResponseWriter
	r         *http.Request
	api       string
	name      string
	top       map[string]json.RawMessage
	body      []byte
	mark      string // makes this answer's tool calls its own
	tools     translate.Tools
	stream    bool
	rec       *Record
	started   time.Time
	committed bool // the client has been told 200
	hideUsage bool // we asked for the usage; the client didn't
}

func (x *exchange) commit(contentType string) {
	if x.committed {
		return
	}
	x.committed = true
	h := x.w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // nginx would hold a stream back
	h.Set("X-Inferyard-Model", x.rec.Model)
	h.Set("X-Inferyard-Machine", x.rec.Machine)
	x.w.WriteHeader(200)
}

func (x *exchange) flush() { http.NewResponseController(x.w).Flush() }

// stillHere tells a waiting client nothing is wrong, in a way every reader of its API skips.
func (x *exchange) stillHere() {
	if !x.stream {
		return
	}
	x.commit("text/event-stream")
	if x.api == "messages" {
		io.WriteString(x.w, "event: ping\ndata: {\"type\":\"ping\"}\n\n")
	} else {
		io.WriteString(x.w, ": still working\n\n")
	}
	x.flush()
}

// fail ends the exchange with an error: as the answer, or inside the stream when that has begun.
func (x *exchange) fail(status int, text []byte) {
	x.rec.Status = status
	said := translate.Error(x.api, status, text)
	var e struct{ Error struct{ Message string } }
	json.Unmarshal(said, &e)
	x.rec.Error = e.Error.Message
	if !x.committed {
		x.w.Header().Set("Content-Type", "application/json")
		x.w.WriteHeader(status)
		x.w.Write(said)
		return
	}
	switch x.api {
	case "messages":
		fmt.Fprintf(x.w, "event: error\ndata: %s\n\n", said)
	case "responses":
		x.w.Write(translate.ResponseFailed(x.rec.Error))
	default:
		fmt.Fprintf(x.w, "data: %s\n\ndata: [DONE]\n\n", said)
	}
	x.flush()
}

// with is the request's body for one server: the model by its own name there, and usage asked for.
func (x *exchange) with(b backend, native bool) ([]byte, error) {
	if !native && x.api == "responses" {
		body, tools, err := translate.FromResponses(x.body, b.model.ID)
		x.tools = tools
		return body, err
	}
	if !native {
		return translate.Request(x.body, b.model.ID)
	}
	top := map[string]json.RawMessage{}
	if err := json.Unmarshal(x.body, &top); err != nil {
		return nil, err
	}
	top["model"], _ = json.Marshal(b.model.ID)
	if x.stream && (x.api == "chat" || x.api == "completions") {
		var o map[string]any
		json.Unmarshal(top["stream_options"], &o)
		if o == nil {
			o = map[string]any{}
		}
		x.hideUsage = o["include_usage"] != true
		o["include_usage"] = true
		top["stream_options"], _ = json.Marshal(o)
	}
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	err := e.Encode(top)
	return out.Bytes(), err
}

// native says whether a server is asked in the client's own API. For Responses that is only when it must be: what engines
// make of it differs (some refuse a request for merely listing a tool of OpenAI's), and the chat API they agree on. A
// request that continues a conversation the server kept can go no other way.
func (x *exchange) native(b backend) bool {
	switch x.api {
	case "messages":
		return slices.Contains(b.server.APIs, "messages")
	case "responses":
		return !slices.Contains(b.server.APIs, "chat") || (slices.Contains(b.server.APIs, "responses") && len(x.top["previous_response_id"]) > 4)
	}
	return true
}

// try sends the request to one server. It returns false when nothing has reached the client and another may be asked.
func (x *exchange) try(b backend, last bool) bool {
	native := x.native(b)
	x.rec.Model, x.rec.Machine, x.rec.Place, x.rec.Queued = b.model.ID, b.name, b.place, b.full()
	body, err := x.with(b, native)
	if errors.Is(err, translate.ErrKept) {
		x.fail(400, []byte(err.Error()))
		return true
	} else if err != nil {
		x.fail(400, []byte("The request could not be read."))
		return true
	}
	path := pathOf[x.api]
	if !native {
		path = pathOf["chat"]
	}
	ctx, cancel := context.WithCancel(x.r.Context())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("http://machine/s/%d%s", b.port, path), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, h := range []string{"Accept", "Anthropic-Version", "Anthropic-Beta"} {
		if v := x.r.Header.Get(h); v != "" && (native || h == "Accept") {
			req.Header.Set(h, v)
		}
	}
	x.g.fleet.fly(b.place, 1)
	defer x.g.fleet.fly(b.place, -1)

	type answer struct {
		res *http.Response
		err error
	}
	got := make(chan answer, 1)
	go func() {
		res, err := b.transport.RoundTrip(req)
		got <- answer{res, err}
	}()
	quiet := time.NewTicker(quietFor)
	defer quiet.Stop()
	var a answer
	for waiting := true; waiting; {
		select {
		case a = <-got:
			waiting = false
		case <-quiet.C:
			x.stillHere()
		}
	}
	if x.r.Context().Err() != nil {
		if a.res != nil {
			a.res.Body.Close()
		}
		x.rec.Status, x.rec.Error = 499, "The client went away."
		return true
	}
	if a.err != nil {
		if !last {
			return false
		}
		x.fail(503, []byte(b.name+" stopped answering, and nothing else serves "+x.name+"."))
		return true
	}
	defer a.res.Body.Close()
	if a.res.StatusCode != 200 {
		text, _ := io.ReadAll(io.LimitReader(a.res.Body, 1<<20))
		if again := a.res.StatusCode == 429 || a.res.StatusCode >= 500; again && !last {
			return false
		}
		if a.res.Header.Get("X-Inferyard-Down") != "" {
			text = []byte("The server for " + b.model.ID + " on " + b.name + " isn't answering.")
		}
		x.fail(a.res.StatusCode, text)
		return true
	}
	x.rec.Status = 200
	if strings.HasPrefix(a.res.Header.Get("Content-Type"), "text/event-stream") {
		x.pour(a.res.Body, native, quiet)
		return true
	}
	x.whole(a.res, native)
	return true
}

func (x *exchange) whole(res *http.Response, native bool) {
	data, err := io.ReadAll(res.Body)
	if err != nil {
		x.fail(502, []byte("The answer was cut off."))
		return
	}
	var m meter
	m.read(data)
	x.rec.In, x.rec.Cached, x.rec.Out, x.rec.Tools = m.in, m.cached, m.out, calls.Match(data)
	if !native {
		if x.api == "responses" {
			data, err = translate.ToResponse(data, x.name, x.tools)
		} else {
			data, err = translate.Answer(data, x.name)
		}
		if err != nil {
			x.fail(502, []byte("The model's answer could not be read."))
			return
		}
	}
	data = translate.UniqueIDs(data, x.mark)
	x.commit(first(res.Header.Get("Content-Type"), "application/json"))
	x.w.Write(data)
}

// says matches a piece of an answer that carries something the model wrote or thought.
var says = regexp.MustCompile(`"(?:content|reasoning_content|reasoning|text|thinking|arguments|partial_json|delta)"\s*:\s*"[^"]`)

// calls matches a piece of an answer in which the model uses a tool.
var calls = regexp.MustCompile(`"tool_calls"\s*:\s*\[\s*\{|"type"\s*:\s*"(?:tool_use|function_call|custom_tool_call)"`)

// ended matches the last event of a response.
var ended = regexp.MustCompile(`"type"\s*:\s*"response\.(?:completed|incomplete|failed)"`)

func (x *exchange) pour(from io.Reader, native bool, quiet *time.Ticker) {
	x.commit("text/event-stream")
	x.flush()
	type piece struct {
		line []byte
		err  error
	}
	pieces := make(chan piece, 64)
	gone := x.r.Context().Done()
	go func() {
		lines := bufio.NewReaderSize(from, 64<<10)
		for {
			line, err := lines.ReadBytes('\n')
			select {
			case pieces <- piece{line, err}:
			case <-gone:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	var m meter
	var made interface { // the other API's events, when the server doesn't speak the client's
		Data([]byte) []byte
		End() []byte
	}
	if !native && x.api == "responses" {
		made = translate.NewResponseStream(x.name, x.tools)
	} else if !native {
		made = translate.NewStream(x.name)
	}
	finished, skipBlank := false, false
	defer func() { x.rec.In, x.rec.Cached, x.rec.Out = m.in, m.cached, m.out }()
	for {
		select {
		case <-gone:
			x.rec.Status, x.rec.Error = 499, "The client went away."
			return
		case <-quiet.C:
			x.stillHere()
		case p := <-pieces:
			quiet.Reset(quietFor)
			if data, is := bytes.CutPrefix(bytes.TrimRight(p.line, "\r\n"), []byte("data:")); is {
				data = bytes.TrimSpace(data)
				m.read(data)
				if x.rec.FirstMs == 0 && says.Match(data) {
					x.rec.FirstMs = max(1, int(time.Since(x.started).Milliseconds()))
				}
				x.rec.Tools = x.rec.Tools || calls.Match(data)
				finished = finished || string(data) == "[DONE]" || bytes.Contains(data, []byte(`"message_stop"`)) || ended.Match(data)
				if made != nil {
					x.w.Write(translate.UniqueIDs(made.Data(data), x.mark))
				} else if x.hideUsage && usageOnly(data) {
					skipBlank = true
				} else {
					x.w.Write(translate.UniqueIDs(p.line, x.mark))
				}
			} else if made == nil {
				if blank := len(bytes.TrimSpace(p.line)) == 0; !blank || !skipBlank {
					x.w.Write(p.line)
				}
				skipBlank = false
			}
			if len(pieces) == 0 {
				x.flush()
			}
			if p.err == nil {
				continue
			}
			if !errors.Is(p.err, io.EOF) || !finished {
				// Half an answer must not pass for a whole one.
				x.fail(502, []byte("The model stopped in the middle of its answer."))
				return
			}
			if made != nil {
				x.w.Write(translate.UniqueIDs(made.End(), x.mark))
			}
			x.flush()
			return
		}
	}
}

// usageOnly is the last chunk of a stream whose usage was asked for: no choices, which some clients trip over.
func usageOnly(data []byte) bool {
	if !bytes.Contains(data, usageWord) {
		return false
	}
	var c struct {
		Choices *[]json.RawMessage `json:"choices"`
		Usage   json.RawMessage    `json:"usage"`
	}
	return json.Unmarshal(data, &c) == nil && c.Choices != nil && len(*c.Choices) == 0 && len(c.Usage) > 4
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

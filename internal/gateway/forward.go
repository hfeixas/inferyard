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
	"sync"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/translate"
)

// quietFor is how long a stream may say nothing before we tell the client we are still here. A large prompt can take
// many minutes to read; nothing between here and the client should take that for a dead connection.
var quietFor = 15 * time.Second

const mostBody = 256 << 20

// keyOf is the key a request carries, however its client sends one.
func keyOf(r *http.Request) string {
	if k := r.Header.Get("X-Api-Key"); k != "" {
		return k
	}
	kind, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if strings.EqualFold(kind, "bearer") {
		return strings.TrimSpace(key)
	}
	if _, password, ok := r.BasicAuth(); ok { // as in http://any:KEY@gateway:4141
		return password
	}
	return ""
}

func (g *Gateway) refuse(w http.ResponseWriter, api string, status int, message string) {
	g.refuseAs(w, api, status, "", message)
}

func (g *Gateway) refuseAs(w http.ResponseWriter, api string, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	text, _ := json.Marshal(map[string]any{"error": map[string]string{"message": message, "code": code}})
	w.Write(translate.Error(api, status, text))
}

// tag is a client's own label for a request, kept short and plain.
func tag(r *http.Request, name string) string {
	v := strings.TrimSpace(r.Header.Get("X-Inferyard-" + name))
	return string([]rune(v)[:min(len([]rune(v)), 120)])
}

// ask serves one request for a model, in the client's API.
func (g *Gateway) ask(api string) http.HandlerFunc { return g.askAs(api, g.client) }

// tryPage asks for whoever is signed in to the page. It has no key, so that none has to be made to try a model, but its
// requests are counted, limited and listed like a tool's.
func tryPage(*http.Request) (Key, string) { return Key{ID: "try", Name: "Try page"}, "" }

// askAs is ask for a client that is known by other means than its key.
func (g *Gateway) askAs(api string, who func(*http.Request) (Key, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		g.asking.Add(1)
		defer g.asking.Add(-1)
		client, wrong := who(r)
		if wrong != "" {
			g.refuse(w, api, 401, wrong)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mostBody))
		if err != nil {
			g.refuse(w, api, 413, "The request is too large.")
			return
		}
		var top map[string]json.RawMessage
		if jobs[api].form {
			if top, err = fields(r.Header.Get("Content-Type"), body); err != nil {
				g.refuse(w, api, 400, "The request isn't a form (multipart/form-data).")
				return
			}
		} else if json.Unmarshal(body, &top) != nil {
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
		rec := Record{At: time.Now().UTC(), Client: client.Name, Key: client.ID, Asked: name, Run: tag(r, "Run"), Task: tag(r, "Task"), Agent: tag(r, "Agent")}
		needs := sync.OnceValue(func() need { return needFor(api, top, len(body)) })
		if jobs[api].kind == "chat" {
			rec.Talk = g.talks.of(client, r.Header, top)
			rec.EffortRequested = needs().effort.String()
		} else {
			rec.Job = api
		}
		nobody := func(status int, short, message string) { // counted too, so a tool with a wrong name in its settings can be seen
			g.refuse(w, api, status, message)
			rec.Status, rec.Error = status, short
			g.ledger.add(rec)
			g.events.say("request", rec)
		}
		turned := func(stop *refusal) { // away by a limit
			rec.Status, rec.Error, rec.Limit, rec.By = stop.status, stop.short, stop.kind, stop.on
			if g.gate.tell(client.ID, stop) {
				g.ledger.add(rec)
				g.events.say("request", rec)
			} else { // the log hears of it once in a while, the counters each time
				g.ledger.tallies.add(rec)
			}
		}
		limited := func(stop *refusal) {
			stop.headers(w.Header())
			g.refuseAs(w, api, stop.status, stop.code(), stop.message)
			turned(stop)
		}
		g.fleet.await(r.Context(), name)
		if !client.may(name, g.fleet.backends()) {
			limited(&refusal{status: 403, kind: "models", on: keyScope(client.ID), short: "Its key may not ask for that.", message: fmt.Sprintf("This key can't be used for %q. It may ask for %s.", name, listed(client.Models))})
			return
		}
		pass := g.gate.queue(g.store.asker(client), needs)
		if stop := pass.wait(g.gate.wait, r.Context().Done()); stop != nil {
			limited(stop)
			return
		}
		defer func() { pass.leave(rec) }()
		talk, whole := conversation(client, name, r.Header, top)
		order, alias := g.fleet.route(name, talk, whole, needs)
		if g.goesByAuto(name, alias) {
			n := needs()
			if kind, _ := autoKind(name); kind != "" {
				n.kind, n.why = kind, "that is what was asked for"
			}
			rec.Why = n.kind + ": " + n.why
			if len(order) == 0 {
				why, status := n.noneFor(g.fleet.backends()), 400
				if len(g.fleet.backends()) == 0 {
					status = 503
				}
				nobody(status, why, why)
				return
			}
		}
		if len(order) > 0 {
			there := order[0]
			if order = fit(api, order); len(order) == 0 {
				said := g.notFor(api, name, there)
				nobody(400, said, said)
				return
			}
		}
		if len(order) > 0 && jobs[api].kind == "chat" {
			n := needs()
			if order = compatible(order, n); len(order) == 0 {
				said := "No deployment of " + name + " supports this request."
				if n.effort.Level == "none" {
					said = "No deployment of " + name + " can answer this request with thinking off."
				} else if n.images || n.tools {
					said = "No deployment of " + name + " supports the requested images or tools."
				}
				nobody(400, said, said)
				return
			}
		}
		if not := leftOut(r); len(not) > 0 && len(order) > 0 {
			only := order[0].model.ID
			order = slices.DeleteFunc(order, func(b backend) bool { return not[family(b.model.ID)] })
			if len(order) == 0 {
				said := fmt.Sprintf("%q can only go to %s right now, and the request leaves that model out (X-Inferyard-Not).", name, only)
				nobody(404, said, said)
				return
			}
		}
		var without []Step
		if i := slices.IndexFunc(order, backend.cloud); i >= 0 {
			all := pass.cloud(name, needs) // what keeps it from every cloud
			var stop *refusal
			order = slices.DeleteFunc(order, func(b backend) bool {
				if !b.cloud() {
					return false
				}
				no := all
				if no == nil {
					no = pass.pay(name, b, g.priceFor(api, b), needs)
				}
				if no != nil && (all == nil || stop == nil) {
					without = append(without, Step{Model: b.model.ID, Machine: b.name, What: "was left out. " + no.short})
				}
				if stop == nil {
					stop = no
				}
				return no != nil
			})
			if len(order) == 0 {
				limited(stop)
				return
			}
		}
		if len(order) == 0 {
			if why := g.fleet.why(name); why != "" { // it will be back: worth asking again
				nobody(503, why, why)
			} else {
				nobody(404, fmt.Sprintf("Nothing is serving %q.", name), g.notHere(name, client.Limits))
			}
			return
		}
		if !jobs[api].form {
			body = translate.OwnIDs(body)
		}
		x := &exchange{g: g, w: w, r: r, api: api, name: name, top: top, body: body, unbilled: sync.OnceValue(func() []byte { return translate.Unbilled(body) }), mark: translate.NewMark(), stream: stream, rec: &rec, pass: pass, needs: needs, counted: g.store.countsTokens(client), started: time.Now()}
		if rec.EffortRequested != "" {
			x.effort = needs().effort
		}
		if x.path = alias; alias != "" {
			rec.Path = g.fleet.passed(alias, order[0])
		} else if g.goesByAuto(name, "") {
			x.path = Auto
		}
		if order[0].trial {
			rec.Trial, rec.Why = trialNew, ""
		}
		defer x.at("")
		said := g.again.reads(&rec, body)
		rec.Path = append(rec.Path, without...)
		if key := x.run(order); key != "" {
			g.fleet.settle(talk, key)
		}
		if rec.Trial != "" && !x.server.trial {
			rec.Trial = trialLost
		}
		rec.Ms = int(time.Since(x.started).Milliseconds())
		if x.stop != nil {
			turned(x.stop)
			return
		}
		x.tally()
		rec.Again = said(x.m.tells)
		g.ledger.add(rec)
		g.events.say("request", rec)
		if x.broken {
			panic(http.ErrAbortHandler) // the one way to tell the client that what it has isn't all
		}
		if rec.Status == 200 && jobs[api].kind == "chat" && !needs().images {
			g.scales.learn(rec.Model, needs().prompt, rec.In)
		}
	}
}

// goesByAuto says whether auto had a say in where a name goes.
func (g *Gateway) goesByAuto(name, alias string) bool {
	if alias == "" {
		_, is := autoKind(name)
		return is
	}
	a, _ := aliasFor(g.store.Aliases(), alias)
	return slices.ContainsFunc(a.Targets, func(t string) bool { _, is := autoKind(t); return is })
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
// names the conversation itself, as opencode and Codex do, is taken at its word: they shorten a long one from its start.
func opening(h http.Header, top map[string]json.RawMessage) [][]byte {
	if session := h.Get("X-Session-Affinity"); session != "" {
		return [][]byte{[]byte(session)}
	}
	if key := top["prompt_cache_key"]; len(key) > 4 {
		return [][]byte{key}
	}
	parts, _ := begins(top)
	return parts
}

// begins is how a request's conversation opens, and whether the request goes on from there.
func begins(top map[string]json.RawMessage) (out [][]byte, more bool) {
	out = [][]byte{top["system"]}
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
		return out, len(messages) > len(out)-1
	}
	return append(out, raw), false // all of it in one piece of text
}

// notHere says that nobody has a model, and what there is instead that the key may ask for.
func (g *Gateway) notHere(name string, l Limits) string {
	var have []string
	for _, a := range g.store.Aliases() {
		if l.may(a.Name, nil) {
			have = append(have, a.Name)
		}
	}
	for _, b := range g.fleet.backends() {
		if !slices.Contains(have, b.model.ID) && l.may(b.model.ID, nil) {
			have = append(have, b.model.ID)
		}
	}
	if len(have) == 0 {
		return fmt.Sprintf("Nothing is serving %q, and no machine is offering a model right now.", name)
	}
	return fmt.Sprintf("Nothing is serving %q right now. There is: %s.", name, listed(have))
}

func listed(names []string) string {
	if len(names) > 12 {
		return strings.Join(names[:12], ", ") + fmt.Sprintf(" and %d more", len(names)-12)
	}
	return strings.Join(names, ", ")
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
	unbilled  func() []byte // the body without what is for Anthropic alone
	effort    translate.Effort
	mark      string // makes this answer's tool calls its own
	stream    bool
	rec       *Record
	started   time.Time
	committed bool   // the client has been told 200
	where     string // the model it is at, for the page
	path      string // the name it came by, or auto
	broken    bool   // it has half an answer that can't say so itself

	pass    *hold       // its place among what its key has running
	needs   func() need // what it asks of a model
	stop    *refusal    // the limit that kept it from every server
	counted bool        // someone has limits, so tokens no server counted must be guessed
	atCloud bool        // the server it is with, or was last, is a cloud
	pieces  int         // of an answer that carried something
	beside  []backend   // clouds that were asked as well, and stopped when another answered
	unsent  bool        // the client left while it still waited for its turn
	server  backend     // the server it is with, or was last
	m       meter
}

// tally works out what a request cost beyond what the servers said. A client that leaves early, or a server that doesn't
// count, must not make tokens free.
func (x *exchange) tally() {
	r, n := x.rec, x.needs
	about := amounts{}
	if x.counted && !x.unsent && (r.Status == 200 && r.In+r.Out == 0 || r.Status == 499 || (r.Status == 502 && x.pieces > 0)) {
		if r.In == 0 {
			about.read = n().prompt
		}
		about.written = max(0, x.pieces-r.Out)
		r.About = about.read + about.written
	}
	if x.atCloud {
		r.Cloud, r.Priced = r.In+r.Out+r.About, true
		if x.m.cost != nil && r.About == 0 {
			r.Cost = *x.m.cost
		} else if r.Cloud > 0 || r.Status == 200 {
			x.charge(x.server, amounts{r.In + about.read, r.Cached, x.m.saved, r.Out + about.written})
		}
	}
	for i, b := range x.beside {
		r.Priced = r.Priced || i == 0 && !x.atCloud
		r.About += n().prompt
		r.Cloud += n().prompt
		x.charge(b, amounts{read: n().prompt})
	}
}

// charge adds what a cloud asks for a request.
func (x *exchange) charge(b backend, u amounts) {
	if p := x.g.priceFor(x.api, b); p != nil {
		x.rec.Cost += costs(*p, u)
	} else {
		x.rec.Priced = false
	}
}

// left is for a client that went away before there was an answer.
func (x *exchange) left(open []*attempt) {
	last := len(open) - 1
	x.rec.Status, x.rec.Error, x.unsent = 499, "The client went away.", open[last].waits
	x.drop(open[:last])
}

// drop stops servers whose answers aren't wanted any more.
func (x *exchange) drop(open []*attempt) {
	for _, o := range open {
		if o.quit(); o.b.cloud() && !o.waits {
			x.beside = append(x.beside, o.b)
		}
	}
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
	h.Set("X-Inferyard-At", x.rec.At.Format(time.RFC3339Nano)) // as the log has it
	if x.rec.Why != "" {
		h.Set("X-Inferyard-Why", x.rec.Why)
	}
	if x.rec.EffortRequested != "" {
		h.Set("X-Inferyard-Effort-Requested", x.rec.EffortRequested)
		if x.rec.EffortSent != "" {
			h.Set("X-Inferyard-Effort-Sent", x.rec.EffortSent)
		}
		if x.rec.EffortNote != "" {
			h.Set("X-Inferyard-Effort-Note", x.rec.EffortNote)
		}
	}
	if len(x.rec.Without) > 0 {
		h.Set("X-Inferyard-Without", strings.Join(x.rec.Without, ", "))
	}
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

// claudes are Anthropic's own models, wherever they are.
var claudes = regexp.MustCompile(`(?i)claude|anthropic|opus|sonnet|haiku|fable`)

// with is the request's body for one server: the model by its own name there, and usage asked for.
func (x *exchange) with(a *attempt) ([]byte, error) {
	b := a.b
	if jobs[x.api].form {
		return remodel(x.r.Header.Get("Content-Type"), x.body, b.model.ID)
	}
	asked := x.body
	if x.api == "messages" && !claudes.MatchString(b.model.ID) {
		asked = x.unbilled()
	}
	if !a.native() {
		body, err := asked, error(nil)
		switch x.api {
		case "rerank":
			return translate.ToTEI(body)
		case "messages":
			body, err = translate.Request(body, b.model.ID)
		case "responses":
			body, a.tools, err = translate.FromResponses(body, b.model.ID)
		}
		if err != nil {
			return nil, err
		}
		switch a.speaks {
		case "messages":
			body, a.usage, err = translate.ToMessages(body, b.model.ID, b.model.Context)
		case "responses":
			var made translate.Asking
			made, err = translate.ToResponses(body, b.model.ID, x.memory(a))
			body, a.usage, a.recalled = made.Body, made.Usage, made.Recalled
		}
		if err != nil || x.effort.Level == "" {
			return body, err
		}
		standard := a.speaks == "responses" || a.speaks == "chat" && detect.ChatOff(b.model.ID) == "" && b.server.Engine != "openrouter" && b.server.Engine != "gemini"
		if standard && closest(b.model.Reasoning, x.effort) == x.effort {
			// The Chat and Responses translators sent exactly this tier.
			a.sentEffort = x.effort.Tier()
			if a.sentEffort != x.effort.String() {
				a.effortNote = "Translated to the server's reasoning controls."
			}
			return body, nil
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(body, &top); err != nil {
			return nil, err
		}
		if !a.prepareEffort(top, x.effort) {
			return body, nil
		}
		return encodeRequest(top)
	}
	top := map[string]json.RawMessage{}
	if err := json.Unmarshal(asked, &top); err != nil {
		return nil, err
	}
	top["model"], _ = json.Marshal(b.model.ID)
	a.prepareEffort(top, x.effort)
	if x.stream && (x.api == "chat" || x.api == "completions") {
		var o map[string]any
		json.Unmarshal(top["stream_options"], &o)
		if o == nil {
			o = map[string]any{}
		}
		a.hideUsage = o["include_usage"] != true
		o["include_usage"] = true
		top["stream_options"], _ = json.Marshal(o)
	}
	return encodeRequest(top)
}

func encodeRequest(top map[string]json.RawMessage) ([]byte, error) {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	err := e.Encode(top)
	return out.Bytes(), err
}

// memory is what this client's model wrote before, or nil when its server didn't take that back.
func (x *exchange) memory(a *attempt) translate.Memory {
	if a.afresh {
		return nil
	}
	return memory{x.g.recalls, x.rec.Key + " " + a.b.key()}
}

// speaks is the API a server is asked in: the client's own if it has that. For Responses that is only when it must be:
// what engines make of it differs (some refuse a request for merely listing a tool of OpenAI's), and the chat API they
// agree on. A request that continues a conversation the server kept can go no other way.
func (x *exchange) speaks(b backend) string {
	if (x.api == "chat" || x.api == "messages" || x.api == "responses") && len(x.top["tools"]) > 2 && detect.ToolsNeedResponses(b.model.ID) &&
		(b.has("responses") || b.server.Engine == "azure" && b.model.Only == "") {
		return "responses"
	}
	switch x.api {
	case "rerank":
		if b.server.Engine == "tei" {
			return "tei"
		}
	case "responses":
		if b.has("responses") && (!b.has("chat") || len(x.top["previous_response_id"]) > 4) {
			return "responses"
		}
		return b.nearest()
	case "messages", "chat":
		if !b.has(x.api) {
			return b.nearest()
		}
	}
	return x.api
}

// nearest is the API to translate into for a model.
func (b backend) nearest() string {
	for _, api := range []string{"chat", "messages", "responses"} {
		if b.has(api) {
			return api
		}
	}
	return "chat"
}

// attempt is the request at one server.
type attempt struct {
	b             backend
	api           string // the client's
	speaks        string // the one the server is asked in
	tools         translate.Tools
	usage         bool     // of a stream made into another API's: whether to say it
	hideUsage     bool     // we asked for the usage; the client didn't
	recalled      bool     // it hands back what the model wrote, sealed thoughts and all
	afresh        bool     // it must not: the server couldn't open them
	left          []string // settings that the model doesn't take
	sentEffort    string
	effortNote    string
	effortRefused bool
	nth           int
	began         time.Time
	patience      time.Duration
	odd           bool // silent for longer than its prompt should take
	stop          func()
	hold          *hold
	waits         bool     // for its turn there, before it is sent
	limit         *refusal // that it, or its machine, has reached for today

	status int
	header http.Header
	body   []byte        // a whole answer, or an error's text
	stream io.Reader     // an answer that comes in pieces, once the first is here
	raw    io.ReadCloser // an answer that isn't text
	err    error
}

// native says that the server speaks the client's own API, so that nothing needs translating.
func (a *attempt) native() bool { return a.speaks == a.api }

// quit ends an attempt whose answer isn't wanted, or never came, and gives back its place.
func (a *attempt) quit() { a.stop(); a.hold.drop() }

// open asks a server and hands the attempt to arrived once it has begun to answer, or failed to. When limits make it wait
// for its turn there, sent is told once it has gone.
func (x *exchange) open(b backend, nth int, sent, arrived chan<- *attempt) (*attempt, error) {
	a := &attempt{b: b, nth: nth, api: x.api, speaks: x.speaks(b), began: time.Now(), patience: x.g.patienceFor(b, len(x.body))}
	body, err := x.with(a)
	if err != nil {
		return nil, err
	}
	if jobs[x.api].media {
		a.patience = max(a.patience, mediaPatience)
	}
	fussy := b.key() + " " + a.speaks
	keepEffort := x.effort.Level == "none" || b.auto && x.effort.Level != ""
	body, a.left = x.g.fussy.trim(fussy, body, keepEffort)
	ctx, cancel := context.WithCancel(x.r.Context())
	at := fmt.Sprintf("http://machine/s/%d%s", b.port, x.address(a))
	req, _ := http.NewRequestWithContext(ctx, "POST", at, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if jobs[x.api].form {
		req.Header.Set("Content-Type", x.r.Header.Get("Content-Type"))
	}
	for _, h := range []string{"Accept", "Anthropic-Version", "Anthropic-Beta"} {
		if v := x.r.Header.Get(h); v != "" && (a.native() || h == "Accept") {
			req.Header.Set(h, v)
		}
	}
	if a.speaks == "messages" && req.Header.Get("Anthropic-Version") == "" {
		req.Header.Set("Anthropic-Version", "2023-06-01")
	}
	x.g.fleet.fly(b.place, 1)
	a.stop = sync.OnceFunc(func() { cancel(); x.g.fleet.fly(b.place, -1) })
	a.hold = x.g.gate.queue(server(x.g.store.Limits(), b), x.needs)
	x.pass.also = append(x.pass.also, a.hold)
	waits := a.hold.waiting()
	a.waits = waits
	go func() {
		stop := a.hold.wait(-1, ctx.Done())
		if stop == nil && b.cloud() {
			stop = a.hold.afford(x.name, b, x.g.priceFor(x.api, b), x.needs)
		}
		if stop != nil {
			a.limit = stop
			arrived <- a
			return
		}
		if waits {
			sent <- a
		}
		a.receive(b.transport.RoundTrip(req))
		var learnt []string
		for range 5 { // what it refuses for a reason that can be helped is asked again
			if a.recalled && !a.afresh && a.status == 400 && bytes.Contains(a.body, []byte("encrypted")) { // sealed with a key it no longer has
				a.afresh = true
				made, err := x.with(a)
				if err != nil {
					break
				}
				body, a.left = x.g.fussy.trim(fussy, made, keepEffort)
			} else {
				field, always := refuses(a.status, a.body)
				if keepEffort && effortField(field) {
					a.effortRefused = true
					break
				}
				made, value := without(body, field)
				if made == nil {
					break
				}
				if body = made; otherName[field] == "" {
					a.left = append(a.left, field)
				}
				if !always {
					field += "=" + value
				}
				learnt = append(learnt, field)
			}
			again, _ := http.NewRequestWithContext(ctx, "POST", at, bytes.NewReader(body))
			again.Header = req.Header
			a.receive(b.transport.RoundTrip(again))
		}
		if a.status == 200 && len(learnt) > 0 {
			x.g.fussy.learn(fussy, learnt)
		}
		a.afterTrim(body)
		arrived <- a
	}()
	return a, nil
}

// receive reads an answer up to where it can be passed on: all of it, or the first event of a stream. A server that opens
// a stream and says nothing hasn't answered yet.
func (a *attempt) receive(res *http.Response, err error) {
	if err != nil {
		a.err = err
		return
	}
	a.status, a.header = res.StatusCode, res.Header
	if a.status != 200 {
		defer res.Body.Close()
		a.body, _ = io.ReadAll(io.LimitReader(res.Body, 1<<20))
		return
	}
	kind, _, _ := strings.Cut(a.header.Get("Content-Type"), ";")
	if strings.HasPrefix(kind, "audio/") || strings.HasPrefix(kind, "image/") || kind == "application/octet-stream" {
		a.raw = res.Body
		return
	}
	if kind != "text/event-stream" {
		defer res.Body.Close()
		a.body, a.err = io.ReadAll(res.Body)
		return
	}
	lines := bufio.NewReaderSize(res.Body, 64<<10)
	var lead []byte
	for {
		line, err := lines.ReadBytes('\n')
		if lead = append(lead, line...); err != nil {
			a.err = err
			res.Body.Close()
			return
		}
		if bytes.HasPrefix(line, []byte("data:")) {
			break
		}
	}
	a.stream = io.MultiReader(bytes.NewReader(lead), lines)
}

// verdict is what an answer says of the server: whether another may be asked instead, and what to hold against this one.
func (a *attempt) verdict() (again bool, fault string, sure bool) {
	switch {
	case a.limit != nil || a.effortRefused:
		return true, "", false
	case a.err != nil || a.header.Get("X-Inferyard-Down") != "":
		return true, "It stopped answering.", true
	case a.status == 200:
		return false, "", false
	case a.status == 402:
		return true, "Its account is out of credit.", true
	case a.status == 403 && a.b.cloud() && !detect.RefusesKey(a.status, a.body):
		return true, "", false // it won't do this one: not this model, or not this text
	case a.status == 401 || a.status == 403:
		return true, "It no longer takes the key it was given.", true
	case a.status == 404:
		return true, "", false // it has let go of the model since it was last asked
	case a.status >= 500:
		return true, fmt.Sprintf("It answered with an error %d times in a row, the last one %d.", faultsToRest, a.status), false
	}
	return false, "", false
}

// run asks the servers in order until one answers, and returns which one did, if all went well. A server
// that is silent for oddly long is not given up on: the next is asked beside it, and the first to answer is used.
func (x *exchange) run(order []backend) string {
	arrived, sent := make(chan *attempt, len(order)), make(chan *attempt, len(order))
	var open []*attempt
	defer func() {
		for _, a := range open {
			a.stop()
		}
	}()
	next := 0
	ask := func() bool { // the next server; false when the exchange is over instead
		b := order[next]
		a, err := x.open(b, next, sent, arrived)
		if err != nil {
			said := "The request could not be read."
			if errors.Is(err, translate.ErrKept) || errors.Is(err, translate.ErrOne) {
				said = err.Error()
			}
			x.fail(400, []byte(said))
			return false
		}
		next++
		open = append(open, a)
		x.about(a)
		return true
	}
	if !ask() {
		return ""
	}
	quiet, look := time.NewTicker(quietFor), time.NewTicker(min(time.Second, x.g.health.patience/4))
	defer quiet.Stop()
	defer look.Stop()
	for {
		select {
		case <-x.r.Context().Done():
			x.left(open)
			return ""
		case <-quiet.C:
			x.stillHere()
		case a := <-sent:
			x.step(a, "could take no more at once by its limits, so it waited its turn")
			a.waits, a.began = false, time.Now()
			x.about(a)
		case <-look.C:
			a := open[len(open)-1]
			if a.waits {
				continue
			}
			if !a.odd && x.g.health.silence(a.b.place, a.began) > a.patience {
				a.odd = true
				x.g.rest(a.b, fmt.Sprintf("It took a request and has said nothing for %s.", plainly(time.Since(a.began))), true)
			}
			if a.odd && next < len(order) && !order[next].full() && x.g.health.resting(order[next].key()) == "" {
				x.step(a, "said nothing for "+plainly(time.Since(a.began))+", so another was asked beside it")
				if !ask() {
					return ""
				}
			}
		case a := <-arrived:
			if x.r.Context().Err() != nil {
				x.left(open)
				return ""
			}
			x.about(a)
			x.rec.EffortSent, x.rec.EffortNote = a.sentEffort, a.effortNote
			if a.limit != nil {
				x.rec.EffortSent, x.rec.EffortNote = "", ""
			}
			again, fault, sure := a.verdict()
			if a.err == nil && a.limit == nil && !sure {
				x.g.health.hear(a.b.place)
			}
			switch {
			case a.status == 429 || a.status == 503:
				again = true
				x.g.health.pause(a.b.key(), "It said it is too busy.", asked(a.header))
				x.g.fleet.changed()
			case fault != "":
				x.g.rest(a.b, fault, sure)
			}
			if !again {
				x.drop(slices.DeleteFunc(open, func(o *attempt) bool { return o == a }))
				open = []*attempt{a}
				return x.answer(a)
			}
			switch {
			case a.limit != nil:
				x.step(a, "was passed over. "+a.limit.short)
			case a.status == 429 || a.status == 503:
				x.step(a, "said it is too busy")
			case a.err != nil || a.header.Get("X-Inferyard-Down") != "":
				x.step(a, "stopped answering")
			default:
				x.step(a, fmt.Sprintf("answered with an error, %d", a.status))
			}
			a.quit()
			open = slices.DeleteFunc(open, func(o *attempt) bool { return o == a })
			if len(open) > 0 {
				continue
			}
			if next < len(order) {
				if !ask() {
					return ""
				}
				continue
			}
			switch {
			case a.limit != nil:
				said, _ := json.Marshal(map[string]any{"error": map[string]string{"message": a.limit.message, "code": a.limit.code()}})
				if x.stop = a.limit; !x.committed {
					a.limit.headers(x.w.Header())
				}
				x.fail(a.limit.status, said)
			case a.header.Get("X-Inferyard-Down") != "":
				x.fail(502, []byte("The server for "+a.b.model.ID+" on "+a.b.name+" isn't answering."))
			case a.err != nil:
				x.fail(503, []byte(a.b.name+" stopped answering, and nothing else serves "+x.name+"."))
			case fault != "" && (a.status == 401 || a.status == 403): // the client's own key is fine
				x.fail(502, []byte("The key that "+a.b.name+" was given for "+a.b.model.ID+" is no longer accepted."))
			case a.status == 404 && jobs[x.api].media:
				x.fail(404, []byte(x.g.notFor(x.api, x.name, a.b)))
			default:
				x.fail(a.status, a.body)
			}
			return ""
		}
	}
}

// step records what one server did instead of answering.
func (x *exchange) step(a *attempt, what string) {
	x.rec.Path = append(x.rec.Path, Step{Model: a.b.model.ID, Machine: a.b.name, What: what, Ms: int(time.Since(a.began).Milliseconds())})
}

// about records which server the request is with.
func (x *exchange) about(a *attempt) {
	x.rec.Model, x.rec.Machine, x.rec.Place, x.rec.Queued = a.b.model.ID, a.b.name, a.b.place, a.b.full()
	x.server, x.atCloud = a.b, a.b.cloud()
	x.counted = x.counted || x.atCloud
	x.at(a.b.key())
	x.rec.Tries, x.rec.Before = a.nth, int(a.began.Sub(x.started).Milliseconds())
}

// at says which model a request is at now. An empty one is that it is over.
func (x *exchange) at(key string) {
	if x.path == "" || x.where == key {
		return
	}
	x.g.paths.move(x.path, x.where, key)
	x.where = key
}

// answer passes an answer on, and returns the model and place it came from, if all of it came.
func (x *exchange) answer(a *attempt) string {
	if a.status != 200 {
		x.fail(a.status, a.body)
		return ""
	}
	x.rec.Status, x.rec.Without = 200, a.left
	if a.raw != nil {
		x.carry(a)
	} else if a.stream != nil {
		x.pour(a)
	} else {
		x.whole(a)
	}
	switch {
	case x.rec.Status == 200 && x.rec.Error == "":
		if x.g.health.good(a.b.key()) {
			x.g.fleet.changed()
		}
		return a.b.key()
	case x.rec.Status == 502:
		x.g.rest(a.b, fmt.Sprintf("It stopped in the middle of an answer %d times in a row.", faultsToRest), false)
	}
	return ""
}

func plainly(d time.Duration) string {
	if d < 2*time.Minute {
		return fmt.Sprintf("%d seconds", int(d.Seconds()))
	}
	return fmt.Sprintf("%d minutes", int(d.Minutes()))
}

func (x *exchange) whole(a *attempt) {
	data := a.body
	var err error
	m := &x.m
	m.read(data)
	x.rec.In, x.rec.Cached, x.rec.Out = m.in, m.cached, m.out
	kind := jobs[x.api].kind
	switch kind {
	case "chat", "transcription":
		x.pieces = len(data) / 4
	case "image":
		x.pieces = x.needs().answer
	}
	if kind != "chat" && a.native() { // nothing in it is ours to change
		x.commit(first(a.header.Get("Content-Type"), "application/json"))
		x.w.Write(data)
		return
	}
	x.rec.Tools = calls.Match(data)
	if !a.native() {
		switch a.speaks {
		case "messages":
			data, err = translate.FromMessage(data, x.name)
		case "responses":
			data, err = translate.FromResponse(data, x.name, x.memory(a))
		}
		switch {
		case err != nil:
		case x.api == "rerank":
			data, err = translate.FromTEI(data, x.body, a.b.model.ID)
		case x.api == "responses":
			data, err = translate.ToResponse(data, x.name, a.tools)
		case x.api == "messages":
			data, err = translate.Answer(data, x.name)
		}
		if said := translate.Failure(""); errors.As(err, &said) {
			x.fail(502, []byte(said))
			return
		}
		if err != nil {
			x.fail(502, []byte("The model's answer could not be read."))
			return
		}
	}
	data = translate.UniqueIDs(data, x.mark)
	x.commit(first(a.header.Get("Content-Type"), "application/json"))
	x.w.Write(data)
}

// says matches a piece of an answer that carries something the model wrote or thought.
var says = regexp.MustCompile(`"(?:content|reasoning_content|reasoning|text|thinking|arguments|partial_json|delta)"\s*:\s*"[^"]`)

// calls matches a piece of an answer in which the model uses a tool.
var calls = regexp.MustCompile(`"tool_calls"\s*:\s*\[\s*\{|"type"\s*:\s*"(?:tool_use|function_call|custom_tool_call)"`)

// ended matches the last event of a response, a transcript, speech or a picture.
var ended = regexp.MustCompile(`"type"\s*:\s*"(?:response\.(?:completed|incomplete|failed)|transcript\.text\.done|speech\.audio\.done|image_(?:generation|edit)\.completed)"`)

func (x *exchange) pour(a *attempt) {
	if x.committed { // the headers went out while we waited, and may name another server
		fmt.Fprintf(x.w, ": from %s on %s\n\n", oneLine(x.rec.Model), oneLine(x.rec.Machine))
	}
	x.commit("text/event-stream")
	x.flush()
	quiet := time.NewTicker(quietFor)
	defer quiet.Stop()
	var heard time.Time
	type piece struct {
		line []byte
		more bool // the next line is here already, so they can go out together
		err  error
	}
	pieces := make(chan piece, 64)
	gone := x.r.Context().Done()
	go func() {
		lines := bufio.NewReaderSize(a.stream, 64<<10)
		for {
			line, err := lines.ReadBytes('\n')
			here, _ := lines.Peek(lines.Buffered())
			select {
			case pieces <- piece{line, bytes.IndexByte(here, '\n') >= 0, err}:
			case <-gone:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	m := &x.m
	var made translate.Events // when the server doesn't speak the client's API
	if !a.native() {
		switch x.api {
		case "responses":
			made = translate.NewResponseStream(x.name, a.tools)
		case "messages":
			made = translate.NewStream(x.name)
		}
		var from translate.Events
		switch a.speaks {
		case "messages":
			from = translate.NewChatStream(x.name, a.usage)
		case "responses":
			from = translate.NewOnlyStream(x.name, a.usage, x.memory(a))
		}
		if made == nil {
			made = from
		} else if from != nil {
			made = translate.Through(from, made)
		}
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
			if now := time.Now(); now.Sub(heard) > time.Second {
				heard = now
				x.g.health.hear(a.b.place)
			}
			if data, is := bytes.CutPrefix(bytes.TrimRight(p.line, "\r\n"), []byte("data:")); is {
				data = bytes.TrimSpace(data)
				m.read(data)
				if (x.rec.FirstMs == 0 || x.counted) && says.Match(data) {
					if x.pieces++; x.rec.FirstMs == 0 {
						x.rec.FirstMs = max(1, int(time.Since(x.started).Milliseconds()))
					}
				}
				x.rec.Tools = x.rec.Tools || calls.Match(data)
				finished = finished || string(data) == "[DONE]" || bytes.Contains(data, []byte(`"message_stop"`)) || ended.Match(data)
				if made != nil {
					x.w.Write(translate.UniqueIDs(made.Data(data), x.mark))
				} else if a.hideUsage && usageOnly(data) {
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
			if len(pieces) == 0 && !p.more {
				x.flush()
			}
			if p.err == nil {
				continue
			}
			if !errors.Is(p.err, io.EOF) || !finished {
				// Half an answer must not pass for a whole one.
				x.g.log.Warn("an answer stopped in the middle", "model", a.b.model.ID, "machine", a.b.name, "after", time.Since(a.began).Round(time.Millisecond), "tokens", m.out, "err", p.err)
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

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

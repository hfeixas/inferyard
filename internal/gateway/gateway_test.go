package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
	"github.com/hfeixas/inferyard/internal/detect"
)

type yard struct {
	t    *testing.T
	g    *Gateway
	url  string
	key  string
	stop func()
	dir  string
	own  *Fresh
	// strict makes the engines answer test requests like any other, once they have joined.
	strict atomic.Bool
	// shape changes the next engine's server before it joins.
	shape func(*detect.Server)
}

func newYard(t *testing.T) *yard {
	t.Helper()
	dir := t.TempDir()
	g, fresh, err := New(dir, "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := g.store.AddKey("tests", Limits{})
	if err != nil {
		t.Fatal(err)
	}
	y := &yard{t: t, url: "http://" + l.Addr().String(), key: key, dir: dir, own: fresh}
	y.serve(g, l)
	t.Cleanup(func() { y.stop() })
	return y
}

func (y *yard) serve(g *Gateway, l net.Listener) {
	ctx, stop := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() { g.Serve(ctx, l, nil); close(over) }()
	y.g, y.stop = g, func() { stop(); <-over }
}

// engine is a pretend model server on a pretend machine, joined to the yard through a real agent and tunnel. One on a
// machine called "cloud" stands for a paid one elsewhere, and is offered.
func (y *yard) engine(name string, models []string, slots int, handle http.HandlerFunc) *httptest.Server {
	y.t.Helper()
	speaks := []string{"chat"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" { // the agent asking how busy it is
			w.WriteHeader(404)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) == "{}" { // the agent asking which APIs it speaks
			w.WriteHeader(map[bool]int{true: 400, false: 404}[slices.Contains(speaks, apiAt(r.URL.Path))])
			return
		}
		if strings.Contains(string(body), `"max_tokens":1,`) && !y.strict.Load() {
			fmt.Fprint(w, `{"choices":[]}`)
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		handle(w, r)
	}))
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	s := detect.Server{Port: port, Engine: "vllm", State: detect.Ready, Base: srv.URL, Key: "secret-of-" + name, APIs: []string{"chat"}, Load: &detect.Load{Slots: slots}, Cloud: name == "cloud"}
	if s.Cloud {
		y.g.store.Share(place(name, port), true)
	}
	for _, m := range models {
		s.Models = append(s.Models, detect.Model{ID: m, Loaded: true, Kind: "chat", Context: 1000})
	}
	if y.shape != nil {
		y.shape(&s)
		speaks = s.APIs
	}
	gw, _ := url.Parse(y.url)
	ctx, stop := context.WithCancel(context.Background())
	y.t.Cleanup(func() { stop(); srv.CloseClientConnections(); srv.Close() })
	go agent.New(agent.Options{Gateway: gw, Token: y.own.Join, ID: name, Secret: "secret of " + name, Name: name, Log: slog.New(slog.DiscardHandler),
		Find: func(context.Context, detect.Options) ([]detect.Server, error) { return []detect.Server{s}, nil }}).Run(ctx)
	for range 200 {
		for _, b := range y.g.fleet.backends() {
			if b.machine == name {
				return srv
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	y.t.Fatalf("%s never joined: %+v", name, y.g.fleet.view())
	return nil
}

func (y *yard) post(path, body string, more ...string) (*http.Response, string) {
	y.t.Helper()
	return y.send("POST", path, body, more...)
}

func (y *yard) send(method, path, body string, more ...string) (*http.Response, string) {
	y.t.Helper()
	req, _ := http.NewRequest(method, y.url+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+y.key)
	for i := 0; i+1 < len(more); i += 2 {
		req.Header.Set(more[i], more[i+1])
	}
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		y.t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusSwitchingProtocols { // it never ends by itself
		return res, ""
	}
	data, _ := io.ReadAll(res.Body)
	return res, string(data)
}

func sse(w http.ResponseWriter, data ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, d := range data {
		fmt.Fprintf(w, "data: %s\n\n", d)
		w.(http.Flusher).Flush()
	}
}

const (
	hello = `{"id":"1","choices":[{"index":0,"delta":{"content":"Hello"}}]}`
	stop  = `{"id":"1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
	used  = `{"id":"1","choices":[],"usage":{"prompt_tokens":20,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":16}}}`
)

func TestAskInBothAPIs(t *testing.T) {
	y := newYard(t)
	var auth, asked atomic.Value
	y.engine("spark", []string{"real-model"}, 1, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		auth.Store(r.Header.Get("Authorization"))
		asked.Store(string(body))
		sse(w, hello, stop, used, "[DONE]")
	})
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"real-model"}})
	y.g.store.SetAlias(Alias{Name: "claude-*", Targets: []string{"real-model"}})

	res, got := y.post("/v1/chat/completions", `{"model":"coding","stream":true,"messages":[{"role":"user","content":"a <b> & c"}]}`, "X-Inferyard-Run", "r1", "X-Inferyard-Task", "t1")
	if res.StatusCode != 200 || !strings.Contains(got, "Hello") || !strings.HasSuffix(got, "data: [DONE]\n\n") {
		t.Fatalf("%d %q", res.StatusCode, got)
	}
	if strings.Contains(got, "usage") {
		t.Error("the client was sent a chunk it didn't ask for")
	}
	if auth.Load() != "Bearer secret-of-spark" {
		t.Errorf("the server got %v for a key", auth.Load())
	}
	if s := asked.Load().(string); !strings.Contains(s, `"real-model"`) || !strings.Contains(s, "a <b> & c") {
		t.Errorf("the server was sent %s", s)
	}

	res, got = y.post("/v1/messages", `{"model":"claude-opus-9","max_tokens":50,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if res.StatusCode != 200 || !strings.Contains(got, `"text":"Hello"`) || !strings.Contains(got, `"cache_read_input_tokens":16`) || !strings.Contains(got, "event: message_stop") {
		t.Fatalf("%d %q", res.StatusCode, got)
	}

	rs := y.g.ledger.latest(9, func(r Record) bool { return r.Run == "r1" })
	if len(rs) != 1 || rs[0].In != 20 || rs[0].Cached != 16 || rs[0].Out != 3 || rs[0].Task != "t1" || rs[0].Asked != "coding" || rs[0].Model != "real-model" || rs[0].FirstMs == 0 {
		t.Errorf("recorded %+v", rs)
	}
}

func TestStrangersAndStrangeNames(t *testing.T) {
	y := newYard(t)
	y.engine("mac", []string{"m"}, 1, func(w http.ResponseWriter, r *http.Request) {})
	good := y.key
	y.key = "iy_wrong"
	if res, got := y.post("/v1/messages", `{"model":"m"}`); res.StatusCode != 401 || !strings.Contains(got, "authentication_error") {
		t.Errorf("%d %s", res.StatusCode, got)
	}
	if res, _ := y.post("/api/keys", `{"name":"x"}`); res.StatusCode != 401 {
		t.Error("a stranger made a key")
	}
	y.key = good
	if res, _ := y.post("/api/keys", `{"name":"x"}`); res.StatusCode != 401 {
		t.Error("a client made a key")
	}
	if res, got := y.post("/v1/chat/completions", `{"model":"nope"}`); res.StatusCode != 404 || !strings.Contains(got, "There is: m") {
		t.Errorf("%d %s", res.StatusCode, got)
	}
	if rs := y.g.ledger.latest(9, func(Record) bool { return true }); len(rs) != 1 || rs[0].Asked != "nope" || rs[0].Status != 404 || rs[0].Client == "" {
		t.Errorf("a known tool's wrong name should be counted, and nothing of a stranger's: %+v", rs)
	}
	res, err := http.Post(y.url+"/agent/report", "application/json", strings.NewReader(`{"id":"evil"}`))
	if err != nil || res.StatusCode != 401 {
		t.Error("a stranger joined")
	}
}

func TestTheNextOneAnswersWhenTheFirstCant(t *testing.T) {
	y := newYard(t)
	first := y.engine("a", []string{"big"}, 4, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	y.engine("b", []string{"small"}, 4, func(w http.ResponseWriter, r *http.Request) { sse(w, hello, stop, "[DONE]") })
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"big", "small"}})
	ask := `{"model":"coding","stream":true,"messages":[{"role":"user","content":"x"}]}`
	for _, when := range []string{"it fails", "it is gone"} {
		if res, got := y.post("/v1/chat/completions", ask); res.StatusCode != 200 || !strings.Contains(got, "Hello") || res.Header.Get("X-Inferyard-Machine") != "b" {
			t.Errorf("when %s: %d %s", when, res.StatusCode, got)
		}
		first.CloseClientConnections()
		first.Close()
	}
	if rs := y.g.ledger.latest(1, func(Record) bool { return true }); rs[0].Tries != 1 {
		t.Errorf("recorded %+v", rs[0])
	}
}

func TestSpillAndStay(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	hold := make(chan struct{})
	answer := func(w http.ResponseWriter, r *http.Request) {
		if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), "wait") {
			sse(w, hello)
			<-hold
		}
		sse(w, hello, stop, "[DONE]")
	}
	y.engine("a", []string{"m"}, 1, answer)
	y.engine("b", []string{"m"}, 1, answer)
	say := func(text string) string {
		res, _ := y.post("/v1/chat/completions", `{"model":"m","stream":true,"messages":[{"role":"user","content":"`+text+`"}]}`)
		return res.Header.Get("X-Inferyard-Machine")
	}
	home := say("hello")
	for range 5 {
		if got := say("hello"); got != home {
			t.Fatalf("a conversation moved from %s to %s while its server was free", home, got)
		}
	}
	busy := make(chan string, 1)
	go func() { busy <- say("wait") }()
	time.Sleep(200 * time.Millisecond)
	free := say("another")
	close(hold)
	if full := <-busy; full == free {
		t.Errorf("both went to %s while the other was free", free)
	}
}

// A tool that names its conversation keeps its place when it shortens a long one, which changes how it opens.
func TestANamedConversationStays(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	hold := make(chan struct{})
	for _, name := range []string{"a", "b"} {
		y.engine(name, []string{"m"}, 4, func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(body(r), "wait") {
				sse(w, hello)
				<-hold
			}
			sse(w, hello, stop, "[DONE]")
		})
	}
	say := func(text, session string) string {
		res, _ := y.post("/v1/chat/completions", `{"model":"m","stream":true,"messages":[{"role":"user","content":"`+text+`"}]}`, "X-Session-Affinity", session)
		return res.Header.Get("X-Inferyard-Machine")
	}
	first := make(chan string, 1)
	go func() { first <- say("wait", "") }()
	time.Sleep(200 * time.Millisecond)
	home := say("the whole of it", "ses_1") // the other one, since that has less to do
	close(hold)
	if busy := <-first; busy == home {
		t.Fatalf("both went to %s", home)
	}
	if got := say("shortened", "ses_1"); got != home {
		t.Errorf("a conversation moved from %s to %s when it was shortened", home, got)
	}
	if got := say("shortened again", ""); got == home {
		t.Errorf("a new conversation went to %s too, so the test above proves nothing", got)
	}
}

func TestASlowModelIsWaitedFor(t *testing.T) {
	old := quietFor
	quietFor = 50 * time.Millisecond
	defer func() { quietFor = old }()
	y := newYard(t)
	y.engine("a", []string{"m"}, 1, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), "break") {
			sse(w, hello)
			return // no end
		}
		sse(w, hello, stop, "[DONE]")
	})
	_, got := y.post("/v1/messages", `{"model":"m","stream":true,"messages":[{"role":"user","content":"x"}]}`)
	if strings.Count(got, "event: ping") < 2 || !strings.Contains(got, "message_stop") {
		t.Errorf("got %q", got)
	}
	_, got = y.post("/v1/chat/completions", `{"model":"m","stream":true,"messages":[{"role":"user","content":"break"}]}`)
	if !strings.Contains(got, ": still working") || !strings.Contains(got, "stopped in the middle") {
		t.Errorf("half an answer passed for a whole one: %q", got)
	}
}

func TestEventsAndModels(t *testing.T) {
	y := newYard(t)
	req, _ := http.NewRequest("GET", y.url+"/api/events", nil)
	req.Header.Set("X-Api-Key", y.key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	heard := make(chan bool, 1)
	go func() {
		for lines := bufio.NewScanner(res.Body); lines.Scan(); {
			if lines.Text() == "event: fleet" {
				heard <- true
				return
			}
		}
	}()
	y.engine("a", []string{"m"}, 1, func(http.ResponseWriter, *http.Request) {})
	select {
	case <-heard:
	case <-time.After(3 * time.Second):
		t.Error("nobody was told a machine joined")
	}
	y.g.store.SetAlias(Alias{Name: "fast", Targets: []string{"m"}})
	y.g.store.SetAlias(Alias{Name: "gone", Targets: []string{"not-running"}})
	req, _ = http.NewRequest("GET", y.url+"/v1/models", nil)
	req.Header.Set("X-Api-Key", y.key)
	list, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer list.Body.Close()
	var out struct {
		Data []struct {
			ID      string
			Context int `json:"context_length"`
		}
	}
	json.NewDecoder(list.Body).Decode(&out)
	if len(out.Data) != 3 || out.Data[0].ID != "auto" || out.Data[1].ID != "fast" || out.Data[1].Context != 1000 || out.Data[2].ID != "m" {
		t.Errorf("got %+v", out.Data)
	}
}

func TestResponsesForAChatServer(t *testing.T) {
	y := newYard(t)
	turn := 0
	var second string
	y.engine("box", []string{"m"}, 2, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(404)
			return
		}
		if turn++; turn == 2 {
			second = string(body)
		}
		sse(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"look","arguments":"{}"}}]}}]}`, `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, `{"choices":[],"usage":{"prompt_tokens":50,"completion_tokens":5}}`, "[DONE]")
	})
	res, text := y.post("/v1/responses", `{"model":"m","stream":true,"input":"hi","tools":[{"type":"function","name":"look","parameters":{"type":"object"}}]}`)
	if res.StatusCode != 200 || !strings.Contains(text, "event: response.completed") {
		t.Fatal(res.StatusCode, text)
	}
	ids := map[string]bool{}
	for _, part := range strings.Split(text, `"call_id":"`)[1:] {
		id, _, _ := strings.Cut(part, `"`)
		ids[id] = true
	}
	if len(ids) != 1 || ids["call_1"] {
		t.Fatalf("one call should have one id of its own, got %v", ids)
	}
	for id := range ids {
		y.post("/v1/responses", `{"model":"m","stream":true,"input":[{"type":"message","role":"user","content":"hi"},{"type":"function_call","call_id":"`+id+`","name":"look","arguments":"{}"},{"type":"function_call_output","call_id":"`+id+`","output":"seen"}]}`)
	}
	if !strings.Contains(second, `"tool_call_id":"call_1"`) || !strings.Contains(second, `"id":"call_1"`) {
		t.Errorf("the engine should see its own id: %s", second)
	}
	v := y.g.fleet.view()[0].Servers[0]
	if !v.Models[0].Tools || v.Free == nil || *v.Free != 2 {
		t.Errorf("tools %v, free %v", v.Models[0].Tools, v.Free)
	}
	if res, text := y.post("/v1/responses", `{"model":"m","previous_response_id":"resp_1","input":"hi"}`); res.StatusCode != 400 || !strings.Contains(text, "whole input") {
		t.Error(res.StatusCode, text)
	}
}

func TestNotTheseModels(t *testing.T) {
	y := newYard(t)
	answer := func(w http.ResponseWriter, r *http.Request) { sse(w, hello, stop, "[DONE]") }
	y.engine("a", []string{"Big-1-4bit"}, 1, answer)
	y.engine("b", []string{"Small-2"}, 1, answer)
	if err := y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"Big-1-4bit", "Small-2"}}); err != nil {
		t.Fatal(err)
	}
	const ask = `{"model":"coding","stream":true,"messages":[{"role":"user","content":"check it"}]}`
	if res, _ := y.post("/v1/chat/completions", ask); res.Header.Get("X-Inferyard-Model") != "Big-1-4bit" {
		t.Error("first choice:", res.Header.Get("X-Inferyard-Model"))
	}
	if res, _ := y.post("/v1/chat/completions", ask, "X-Inferyard-Not", "org/big-1"); res.Header.Get("X-Inferyard-Model") != "Small-2" {
		t.Error("without Big-1:", res.Header.Get("X-Inferyard-Model"))
	}
	res, text := y.post("/v1/chat/completions", ask, "X-Inferyard-Not", "Big-1, Small-2")
	if res.StatusCode != 404 || !strings.Contains(text, "X-Inferyard-Not") {
		t.Error("nothing is left, and it should say so:", res.StatusCode, text)
	}
}

func TestBoundedLineReaderAndRequestSorting(t *testing.T) {
	// readBoundedLine handles normal lines, lines crossing buffer boundaries, and rejects oversized lines.
	r := bufio.NewReaderSize(strings.NewReader("short\n"+strings.Repeat("a", 200)+"\n"), 32)
	line1, err := readBoundedLine(r, 1024)
	if err != nil || string(line1) != "short\n" {
		t.Fatalf("short line = %q, %v", line1, err)
	}
	line2, err := readBoundedLine(r, 1024)
	if err != nil || len(line2) != 201 {
		t.Fatalf("multi-chunk line len = %d, %v", len(line2), err)
	}
	big := bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 300)+"\n"), 32)
	if _, err := readBoundedLine(big, 128); err == nil {
		t.Fatal("accepted oversized SSE line")
	}

	// Store.Client updates Used under RLock/debounced Flush and persists on Flush.
	dir := t.TempDir()
	st, _, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	created, secret, err := st.AddKey("fast-auth", Limits{})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := st.Client(secret)
	if !ok || got.ID != created.ID || got.Used.IsZero() {
		t.Fatalf("Client lookup failed or missed Used timestamp: %+v, %v", got, ok)
	}
	if err := st.Flush(); err != nil {
		t.Fatal(err)
	}
	reopened, _, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if keys := reopened.Keys(); len(keys) != 1 || keys[0].Used.IsZero() {
		t.Fatalf("Flush did not persist Used timestamp: %+v", keys)
	}

	// Request sorting by input/output tokens and single-pass usage breakdowns.
	y := newYard(t)
	now := time.Now().UTC()
	y.g.ledger.add(Record{At: now.Add(-2 * time.Minute), Client: "c1", Asked: "m1", Model: "m1", Status: 200, In: 100, Out: 900, Ms: 200, FirstMs: 50, Run: "r1"})
	y.g.ledger.add(Record{At: now.Add(-time.Minute), Client: "c2", Asked: "m2", Model: "m2", Status: 200, In: 5000, Out: 40, Ms: 400, FirstMs: 80, Run: "r2"})

	_, byIn := y.send("GET", "/api/requests?sort=in", "", y.admin()...)
	var inResp struct{ Requests []Record }
	_ = json.Unmarshal([]byte(byIn), &inResp)
	if len(inResp.Requests) < 2 || inResp.Requests[0].In != 5000 {
		t.Fatalf("sort=in failed: %+v", inResp.Requests)
	}
	_, byOut := y.send("GET", "/api/requests?sort=out", "", y.admin()...)
	var outResp struct{ Requests []Record }
	_ = json.Unmarshal([]byte(byOut), &outResp)
	if len(outResp.Requests) < 2 || outResp.Requests[0].Out != 900 {
		t.Fatalf("sort=out failed: %+v", outResp.Requests)
	}
	_, usageBody := y.send("GET", "/api/usage?hours=24", "", y.admin()...)
	if !strings.Contains(usageBody, `"name":"m1"`) || !strings.Contains(usageBody, `"name":"r2"`) {
		t.Fatalf("usage breakdown missing dimensions: %s", usageBody)
	}
}

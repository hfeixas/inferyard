package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/agent"
	"switchyard/internal/detect"
)

type yard struct {
	t   *testing.T
	g   *Gateway
	url string
	key string
	own *Fresh
}

func newYard(t *testing.T) *yard {
	t.Helper()
	g, fresh, err := New(t.TempDir(), "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(g.Handler())
	t.Cleanup(srv.Close)
	_, key, err := g.store.AddKey("tests")
	if err != nil {
		t.Fatal(err)
	}
	return &yard{t, g, srv.URL, key, fresh}
}

// engine is a pretend model server on a pretend machine, joined to the yard through a real agent and tunnel.
func (y *yard) engine(name string, models []string, slots int, handle http.HandlerFunc) *httptest.Server {
	y.t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) == "{}" { // the agent asking which APIs it speaks
			w.WriteHeader(map[bool]int{true: 400, false: 404}[r.URL.Path == "/v1/chat/completions"])
			return
		}
		if strings.Contains(string(body), `"max_tokens":1,`) {
			fmt.Fprint(w, `{"choices":[]}`)
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		handle(w, r)
	}))
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	s := detect.Server{Port: port, Engine: "vllm", State: detect.Ready, Base: srv.URL, Key: "secret-of-" + name, APIs: []string{"chat"}, Load: &detect.Load{Slots: slots}}
	for _, m := range models {
		s.Models = append(s.Models, detect.Model{ID: m, Loaded: true, Kind: "chat", Context: 1000})
	}
	gw, _ := url.Parse(y.url)
	ctx, stop := context.WithCancel(context.Background())
	y.t.Cleanup(func() { stop(); srv.CloseClientConnections(); srv.Close() })
	go agent.New(agent.Options{Gateway: gw, Token: y.own.Join, ID: name, Name: name, Log: slog.New(slog.DiscardHandler),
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
	req, _ := http.NewRequest("POST", y.url+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+y.key)
	for i := 0; i+1 < len(more); i += 2 {
		req.Header.Set(more[i], more[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		y.t.Fatal(err)
	}
	defer res.Body.Close()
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

	res, got := y.post("/v1/chat/completions", `{"model":"coding","stream":true,"messages":[{"role":"user","content":"a <b> & c"}]}`, "X-Switchyard-Run", "r1", "X-Switchyard-Task", "t1")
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
	y.key = "sy_wrong"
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
		if res, got := y.post("/v1/chat/completions", ask); res.StatusCode != 200 || !strings.Contains(got, "Hello") || res.Header.Get("X-Switchyard-Machine") != "b" {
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
		return res.Header.Get("X-Switchyard-Machine")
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
	if len(out.Data) != 2 || out.Data[0].ID != "fast" || out.Data[0].Context != 1000 || out.Data[1].ID != "m" {
		t.Errorf("got %+v", out.Data)
	}
}

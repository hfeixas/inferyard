package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/tunnel"
)

// a model server that counts the real requests it gets, and answers as told.
func model(t *testing.T, status int) (s detect.Server, asked *atomic.Int32, last *atomic.Pointer[http.Request]) {
	asked, last = new(atomic.Int32), new(atomic.Pointer[http.Request])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) == "{}" {
			w.WriteHeader(map[bool]int{true: 400, false: 404}[r.URL.Path == "/v1/chat/completions"])
			return
		}
		if r.Method == "POST" {
			asked.Add(1)
			last.Store(r)
		}
		w.WriteHeader(status)
		io.WriteString(w, `{"choices":[]}`)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	return detect.Server{Port: port, Engine: "vllm", State: detect.Ready, Base: srv.URL, Models: []detect.Model{{ID: "m", Loaded: true, Kind: "chat"}}}, asked, last
}

func started(t *testing.T, find func() []detect.Server) (*Agent, func() Report) {
	var mu sync.Mutex
	var got Report
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/report" { // another agent on this machine finds this server too, and asks what it is
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		got = Report{}
		json.NewDecoder(r.Body).Decode(&got)
	}))
	t.Cleanup(gw.Close)
	u, _ := url.Parse(gw.URL)
	a := New(Options{Gateway: u, Token: "join", Plain: true, ID: "id", Name: "box", Log: slog.New(slog.DiscardHandler), Find: func(context.Context, detect.Options) ([]detect.Server, error) { return find(), nil }})
	return a, func() Report { mu.Lock(); defer mu.Unlock(); return got }
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 1000 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("never: " + what)
}

func TestAServerIsTestedOnceThenOffered(t *testing.T) {
	good, asked, _ := model(t, 200)
	a, report := started(t, func() []detect.Server { return []detect.Server{good} })
	a.scan(t.Context())
	if err := a.report(t.Context()); err != nil {
		t.Fatal(err)
	}
	until(t, "ready", func() bool { r := report(); return len(r.Servers) == 1 && r.Servers[0].State == detect.Ready })
	for range 5 {
		a.scan(t.Context())
	}
	time.Sleep(100 * time.Millisecond)
	if n := asked.Load(); n != 1 {
		t.Errorf("asked %d times, want once", n)
	}
	if apis := report().Servers[0].APIs; len(apis) != 1 || apis[0] != "chat" {
		t.Errorf("apis %v", apis)
	}
}

func TestWhatIsNotAsked(t *testing.T) {
	busy, busyAsked, _ := model(t, 200)
	busy.Load = &detect.Load{Slots: 1, Running: 1}
	cloud, cloudAsked, _ := model(t, 200)
	cloud.Cloud = true
	asleep, asleepAsked, _ := model(t, 200)
	asleep.Models[0].Loaded = false
	a, report := started(t, func() []detect.Server { return []detect.Server{busy, cloud, asleep} })
	a.scan(t.Context())
	until(t, "busy one offered", func() bool { r := report(); return len(r.Servers) == 3 && r.Servers[0].State == detect.Ready })
	if busyAsked.Load()+cloudAsked.Load()+asleepAsked.Load() != 0 {
		t.Error("asked a server that should have been left alone")
	}
}

func TestAProxyIsNotTestedAgainWhenItsEngineGetsBusy(t *testing.T) {
	proxy, asked, _ := model(t, 200)
	proxy.Engine = "openai-compatible"
	other, _, _ := model(t, 200)
	var n atomic.Int32
	a, report := started(t, func() []detect.Server {
		o := other
		if n.Add(1)%2 == 0 {
			o.Load = &detect.Load{Slots: 1, Running: 1}
			o.State = detect.Failing
		}
		return []detect.Server{proxy, o}
	})
	a.scan(t.Context())
	until(t, "ready", func() bool { r := report(); return len(r.Servers) == 2 && r.Servers[0].State == detect.Ready })
	for range 6 {
		a.scan(t.Context())
	}
	time.Sleep(100 * time.Millisecond)
	if asked.Load() != 1 {
		t.Errorf("asked %d times, want once", asked.Load())
	}
}

func TestAServerThatDoesNotAnswerIsNotOffered(t *testing.T) {
	bad, _, _ := model(t, 502)
	a, report := started(t, func() []detect.Server { return []detect.Server{bad} })
	a.scan(t.Context())
	var r Report
	defer func() {
		if t.Failed() {
			t.Logf("the last report was %+v", r)
		}
	}()
	until(t, "failing", func() bool {
		r = report()
		return len(r.Servers) == 1 && r.Servers[0].State == detect.Failing && strings.Contains(r.Servers[0].Why, "502")
	})
}

func TestOnlyFoundServersCanBeReached(t *testing.T) {
	good, _, last := model(t, 200)
	good.Key = "the server's own"
	a, _ := started(t, func() []detect.Server { return []detect.Server{good} })
	a.scan(t.Context())
	ask := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(`{"model":"m"}`))
		r.Header.Set("Authorization", "Bearer someone else's")
		r.Header.Set("X-Api-Key", "someone else's")
		r.Header.Set("Cookie", "a=b")
		a.ServeHTTP(w, r)
		return w
	}
	at := "/s/" + strconv.Itoa(good.Port)
	if w := ask("POST", at+"/v1/chat/completions"); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if h := last.Load().Header; h.Get("Authorization") != "Bearer the server's own" || h.Get("X-Api-Key") != "the server's own" || h.Get("Cookie") != "" {
		t.Errorf("sent on %v", h)
	}
	for _, bad := range []struct{ method, path string }{{"GET", at + "/v1/chat/completions"}, {"POST", at + "/admin/unload"}, {"POST", at + "/v1/../admin"}, {"POST", "/s/22/v1/chat/completions"}, {"POST", "/s/x/v1/chat/completions"}, {"POST", "/v1/chat/completions"}} {
		if w := ask(bad.method, bad.path); w.Code == 200 {
			t.Errorf("%s %s was let through", bad.method, bad.path)
		}
	}
}

func TestAServerThatStopsIsReportedDown(t *testing.T) {
	gone := detect.Server{Port: 1, Engine: "vllm", State: detect.Ready, Load: &detect.Load{Slots: 1, Running: 1}, Base: "http://127.0.0.1:1", Models: []detect.Model{{ID: "m", Loaded: true, Kind: "chat"}}}
	a, _ := started(t, func() []detect.Server { return []detect.Server{gone} })
	a.scan(t.Context())
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest("POST", "/s/1/v1/chat/completions", strings.NewReader("{}")))
	if w.Code != 502 || w.Header().Get("X-Inferyard-Down") != "1" {
		t.Error(w.Code, w.Header())
	}
	time.Sleep(50 * time.Millisecond) // what the check that scan began finds is of before, and must not count
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.servers[0].State != detect.Failing {
		t.Error("still offered as", a.servers[0].State)
	}
}

// Two servers can finish their tests at the same moment. The report sent last must be the one that counts.
func TestReportsArriveInOrder(t *testing.T) {
	var mu sync.Mutex
	var kept Report
	first := true
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got Report
		json.NewDecoder(r.Body).Decode(&got)
		mu.Lock()
		slow := first
		first = false
		mu.Unlock()
		if slow {
			time.Sleep(150 * time.Millisecond)
		}
		mu.Lock()
		kept = got
		mu.Unlock()
		w.Write([]byte("{}"))
	}))
	defer gateway.Close()
	u, _ := url.Parse(gateway.URL)
	a := New(Options{Gateway: u, Plain: true, ID: "x", Log: slog.New(slog.DiscardHandler)})
	a.servers = []detect.Server{{Port: 1, State: detect.Loading}}
	var wg sync.WaitGroup
	wg.Go(func() { a.report(t.Context()) })
	time.Sleep(50 * time.Millisecond)
	a.mu.Lock()
	a.servers = []detect.Server{{Port: 1, State: detect.Ready}}
	a.mu.Unlock()
	a.report(t.Context())
	wg.Wait()
	if len(kept.Servers) != 1 || kept.Servers[0].State != detect.Ready {
		t.Errorf("the gateway was left with %+v", kept.Servers)
	}
}

// An engine may answer the moment it has the last byte, before the agent has seen that there are no more. The answer must
// arrive whole all the same, however long the prompt.
func TestAnAnswerThatComesAtOnceIsNotCutShort(t *testing.T) {
	const whole = "data: 1\n\ndata: 2\n\ndata: [DONE]\n\n"
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.CopyN(io.Discard, r.Body, r.ContentLength)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, piece := range strings.SplitAfter(whole, "\n\n") {
			io.WriteString(w, piece)
			w.(http.Flusher).Flush()
			time.Sleep(time.Millisecond)
		}
	}))
	defer engine.Close()
	u, _ := url.Parse(engine.URL)
	port, _ := strconv.Atoi(u.Port())
	a := New(Options{Gateway: u, Log: slog.New(slog.DiscardHandler)})
	a.servers = []detect.Server{{Port: port, Base: engine.URL}}
	front := httptest.NewServer(a)
	defer front.Close()
	var wg sync.WaitGroup
	var cut atomic.Int32
	gate := make(chan struct{}, 32)
	for i := range 1500 {
		wg.Go(func() {
			gate <- struct{}{}
			defer func() { <-gate }()
			res, err := http.Post(front.URL+"/s/"+u.Port()+"/v1/chat/completions", "application/json", strings.NewReader(strings.Repeat("x", 100+i*97%60000)))
			if err != nil {
				return // the system had no connection to give, which is another matter
			}
			defer res.Body.Close()
			if got, err := io.ReadAll(res.Body); res.StatusCode == 200 && (err != nil || string(got) != whole) {
				cut.Add(1)
			}
		})
	}
	wg.Wait()
	if n := cut.Load(); n > 0 {
		t.Errorf("%d of 1500 answers were cut short", n)
	}
}

// A report that went to the gateway before this one is sent again at once, not when the next is due.
func TestAGatewayThatDoesntKnowTheMachineIsTold(t *testing.T) {
	t.Parallel()
	var stranger, known atomic.Pointer[time.Time]
	pool := tunnel.NewPool()
	defer pool.Close()
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		switch {
		case r.URL.Path == "/agent/report" && stranger.Load() != nil:
			known.CompareAndSwap(nil, &now)
		case r.URL.Path == "/agent/tunnel" && known.Load() == nil:
			stranger.CompareAndSwap(nil, &now)
			http.Error(w, "that machine hasn't reported yet", 409)
		case r.URL.Path == "/agent/tunnel":
			pool.Accept(w, r)
		}
	}))
	defer gw.Close()
	u, _ := url.Parse(gw.URL)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go New(Options{Gateway: u, Token: "join", Plain: true, ID: "id", Name: "box", Log: slog.New(slog.DiscardHandler), Find: func(context.Context, detect.Options) ([]detect.Server, error) { return nil, nil }}).Run(ctx)
	until(t, "it is known", func() bool { return known.Load() != nil })
	if took := known.Load().Sub(*stranger.Load()); took > 300*time.Millisecond {
		t.Errorf("it said who it is only after %s", took)
	}
	res, err := (&http.Client{Transport: pool.Transport(), Timeout: 2 * time.Second}).Get("http://machine/health")
	if err != nil {
		t.Fatal("it doesn't come back: ", err)
	}
	res.Body.Close()
	if took := time.Since(*stranger.Load()); took > 450*time.Millisecond {
		t.Errorf("it came back only after %s", took)
	}
}

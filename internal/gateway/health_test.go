package gateway

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

func isTest(r *http.Request) bool {
	body, _ := io.ReadAll(r.Body)
	return strings.Contains(string(body), `"max_tokens":1,`)
}

const coding = `{"model":"coding","stream":true,"messages":[{"role":"user","content":"x"}]}`

// by asks and says which machine answered, and how long that took.
func (y *yard) by(body string) (machine, text string, took time.Duration) {
	y.t.Helper()
	began := time.Now()
	res, got := y.post("/v1/chat/completions", body)
	if res.StatusCode != 200 || !strings.Contains(got, "Hello") {
		y.t.Fatalf("%d %s", res.StatusCode, got)
	}
	last := y.g.ledger.latest(1, func(Record) bool { return true })
	return last[0].Machine, got, time.Since(began)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 400 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("never: " + what)
}

// A server that takes requests and never answers: the one waiting there is answered elsewhere, the next doesn't wait at
// all, and once the server answers again it is used again, with nobody's request spent on finding out.
func TestASilentServerIsLeftAloneUntilItAnswers(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.g.health.patience, y.g.health.first = 300*time.Millisecond, 100*time.Millisecond
	var hung atomic.Bool
	var asked, tested atomic.Int32
	hung.Store(true)
	a := func(w http.ResponseWriter, r *http.Request) {
		if isTest(r) {
			tested.Add(1)
		} else {
			asked.Add(1)
		}
		if hung.Load() {
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush() // even the stream is open: there is just nothing in it
			<-r.Context().Done()
			return
		}
		sse(w, hello, stop, "[DONE]")
	}
	y.engine("a", []string{"big"}, 4, a)
	y.engine("b", []string{"small"}, 4, func(w http.ResponseWriter, r *http.Request) { sse(w, hello, stop, "[DONE]") })
	y.strict.Store(true)
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"big", "small"}})

	if m, _, took := y.by(coding); m != "b" || took < 300*time.Millisecond || took > 3*time.Second {
		t.Fatalf("answered by %s after %s", m, took)
	}
	if n, _ := y.g.names(); n[0].State != nameFallback || n[0].Model != "small" || n[0].Why != "big on a isn't answering." {
		t.Errorf("the page says of the name that it is %q, goes to %q, because %q", n[0].State, n[0].Model, n[0].Why)
	}
	for range 3 {
		if m, _, took := y.by(coding); m != "b" || took > 250*time.Millisecond {
			t.Errorf("the next went to %s and took %s", m, took)
		}
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("the silent server was sent %d requests", n)
	}
	last := y.g.ledger.latest(4, func(Record) bool { return true })
	if p := last[3].Path; len(p) != 1 || p[0].Machine != "a" || !strings.HasPrefix(p[0].What, "said nothing for") {
		t.Errorf("the first request's path: %+v", p)
	}
	if p := last[0].Path; len(p) != 1 || !strings.HasPrefix(p[0].What, "was being left alone") {
		t.Errorf("the last request's path: %+v", p)
	}
	seen := false
	for _, m := range y.g.fleet.view() {
		seen = seen || strings.Contains(m.Servers[0].Models[0].Resting, "has said nothing for")
	}
	if !seen {
		t.Error("the page isn't told")
	}
	hung.Store(false)
	eventually(t, "it is used again", func() bool { m, _, _ := y.by(coding); return m == "a" })
	if tested.Load() == 0 {
		t.Error("it came back without being tested")
	}
}

// A long prompt looks just like a stuck server from outside. Its request is never cut off, and its answer is used.
func TestALongPromptIsNeverCutOff(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.g.health.patience = 200 * time.Millisecond
	var cut atomic.Bool
	y.engine("a", []string{"big"}, 4, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			cut.Store(true)
		case <-time.After(1200 * time.Millisecond):
			sse(w, strings.Replace(hello, "Hello", "Hello from a", 1), stop, "[DONE]")
		}
	})
	if m, got, _ := y.by(strings.Replace(coding, "coding", "big", 1)); m != "a" || !strings.Contains(got, "from a") {
		t.Errorf("alone: %s %s", m, got)
	}
	y.engine("b", []string{"small"}, 4, func(w http.ResponseWriter, r *http.Request) { // asked beside it, and slower
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"big", "small"}})
	if m, got, took := y.by(coding); m != "a" || !strings.Contains(got, "from a") || took > 3*time.Second {
		t.Errorf("beside another: %s %s after %s", m, got, took)
	}
	if cut.Load() {
		t.Error("it was cut off")
	}
	if key := y.g.fleet.backends()[0].key(); y.g.health.resting(key) != "" {
		t.Error("it answered, and still rests")
	}
}

// While a server writes to one client, another waiting its turn is not a sign of trouble, and it is never sent a test.
func TestABusyServerIsNeitherTestedNorCalledSilent(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.g.health.patience, y.g.health.first = 1300*time.Millisecond, 50*time.Millisecond
	turn := make(chan struct{}, 1)
	var tested atomic.Int32
	y.engine("a", []string{"big"}, 1, func(w http.ResponseWriter, r *http.Request) {
		if isTest(r) {
			tested.Add(1)
		}
		turn <- struct{}{}
		defer func() { <-turn }()
		for range 15 {
			sse(w, hello)
			time.Sleep(200 * time.Millisecond)
		}
		sse(w, stop, "[DONE]")
	})
	y.engine("b", []string{"small"}, 4, func(w http.ResponseWriter, r *http.Request) { sse(w, hello, stop, "[DONE]") })
	y.strict.Store(true)
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"big", "small"}})
	first := make(chan string, 2)
	for range 2 {
		go func() { m, _, _ := y.by(coding); first <- m }()
		time.Sleep(100 * time.Millisecond)
	}
	for range 2 {
		if m := <-first; m != "a" {
			t.Errorf("one went to %s", m)
		}
	}
	if n := tested.Load(); n > 0 {
		t.Errorf("tested %d times while busy", n)
	}
}

func TestAServerThatKeepsFailingIsRested(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.g.health.first = 300 * time.Millisecond
	var broken atomic.Bool
	var asked atomic.Int32
	broken.Store(true)
	y.engine("a", []string{"big"}, 4, func(w http.ResponseWriter, r *http.Request) {
		if !isTest(r) {
			asked.Add(1)
		}
		if broken.Load() {
			w.WriteHeader(500)
			return
		}
		sse(w, hello, stop, "[DONE]")
	})
	y.engine("b", []string{"small"}, 4, func(w http.ResponseWriter, r *http.Request) { sse(w, hello, stop, "[DONE]") })
	y.strict.Store(true)
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"big", "small"}})
	for range 6 {
		if m, _, _ := y.by(coding); m != "b" {
			t.Fatal("answered by", m)
		}
	}
	if n := asked.Load(); n != faultsToRest {
		t.Errorf("asked %d times", n)
	}
	// Alone, a resting server is still better than none.
	if res, _ := y.post("/v1/chat/completions", strings.Replace(coding, "coding", "big", 1)); res.StatusCode != 500 || asked.Load() != faultsToRest+1 {
		t.Errorf("%d after %d", res.StatusCode, asked.Load())
	}
	broken.Store(false)
	eventually(t, "it is used again", func() bool { m, _, _ := y.by(coding); return m == "a" })
}

func TestATooBusyServerIsLeftAloneAsLongAsItAsks(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var asked atomic.Int32
	y.engine("a", []string{"big"}, 4, func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(503)
			return
		}
		sse(w, hello, stop, "[DONE]")
	})
	y.engine("b", []string{"small"}, 4, func(w http.ResponseWriter, r *http.Request) { sse(w, hello, stop, "[DONE]") })
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"big", "small"}})
	for range 3 {
		if m, _, _ := y.by(coding); m != "b" {
			t.Error("answered by", m)
		}
	}
	if asked.Load() != 1 {
		t.Errorf("asked %d times", asked.Load())
	}
	time.Sleep(time.Second)
	if m, _, _ := y.by(coding); m != "a" {
		t.Error("then answered by", m)
	}
}

func TestPatienceGrowsWithThePrompt(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	b := backend{place: "p:1", model: detect.Model{ID: "m", Loaded: true, Context: 1_000_000}}
	if got := y.g.patienceFor(b, 300); got != 3*time.Minute {
		t.Error("a word:", got)
	}
	if got := y.g.patienceFor(b, 3_000_000); got < 10*time.Hour {
		t.Error("a million tokens at an unknown pace:", got)
	}
	for range 3 {
		y.g.ledger.keep(Record{Place: "p:1", Model: "m", Status: 200, In: 40_000, FirstMs: 25_000, Before: 5_000, Ms: 26_000})
	}
	if got := y.g.patienceFor(b, 3_000_000); got != 2000*time.Second {
		t.Error("a million tokens at 2,000 a second:", got)
	}
}

func TestAModelThatWillBeBackSaysSo(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.engine("a", []string{"big"}, 4, func(w http.ResponseWriter, r *http.Request) {})
	y.g.fleet.mu.Lock()
	y.g.fleet.machines["a"].seen = time.Now().Add(-time.Minute)
	y.g.fleet.mu.Unlock()
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"big"}})
	if why := y.g.fleet.why("coding"); why != "a, which serves big, can't be reached." {
		t.Error(why)
	}
	if res, got := y.post("/v1/chat/completions", strings.Replace(coding, "coding", "nothing", 1)); res.StatusCode != 404 {
		t.Error(res.StatusCode, got)
	}
}

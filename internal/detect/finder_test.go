package detect

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// others are the ports in use already. A test looks at none of them: they are real programs.
func others(t *testing.T) map[int]bool {
	var p ports
	all, err := p.look(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	skip := map[int]bool{}
	for _, l := range all {
		skip[l.Port] = true
	}
	return skip
}

func portOf(s *httptest.Server) int {
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	return n
}

func (f *Finder) sees(t *testing.T, o Options, port int) (Server, bool) {
	t.Helper()
	all, err := f.Find(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if s.Port == port {
			return s, true
		}
	}
	return Server{}, false
}

// ours says whether a request comes from this test: an agent running on the same machine finds its servers too.
func ours(r *http.Request) bool { return r.Header.Get("X-Api-Key") == "this test" }

func TestOtherProgramsAreLeftInPeace(t *testing.T) {
	o := Options{Skip: others(t)}
	var web, more, listed, loads atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ours(r) {
			return
		}
		if web.Add(1); r.URL.Path != "/v1/models" {
			more.Add(1)
		}
		http.NotFound(w, r)
	}))
	defer site.Close()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if ours(r) {
				listed.Add(1)
			}
			io.WriteString(w, `{"data":[{"id":"m","owned_by":"vllm"}]}`)
		case "/metrics":
			if ours(r) {
				loads.Add(1)
			}
			io.WriteString(w, "vllm:num_requests_running "+strconv.Itoa(int(loads.Load()))+"\nvllm:num_requests_waiting 0\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer model.Close()
	o.Keys = map[int]string{portOf(site): "this test", portOf(model): "this test"}
	var f Finder
	for range 5 {
		if _, ok := f.sees(t, o, portOf(site)); ok {
			t.Fatal("a web site isn't an inference server")
		}
	}
	if usual, others := web.Load()-more.Load(), more.Load(); usual > 2 || others != 3 {
		t.Errorf("a web site was asked %d times in 5 looks, and %d times at the addresses few engines use", usual, others)
	}
	s, ok := f.sees(t, o, portOf(model))
	if !ok || s.Engine != "vllm" || s.Load == nil || s.Load.Running != int(loads.Load()) {
		t.Errorf("%v %+v load %+v after %d", ok, s, s.Load, loads.Load())
	}
	if listed.Load() != 1 || loads.Load() < 6 {
		t.Errorf("asked for its models %d times and its load %d times in 6 looks", listed.Load(), loads.Load())
	}
	model.Close()
	if _, ok := f.sees(t, o, portOf(model)); ok {
		t.Error("it stopped, and is still there")
	}
}

func TestHowLongAProgramIsLeftAlone(t *testing.T) {
	for _, c := range []struct {
		s         Server
		age, want time.Duration
	}{
		{Server{own: true}, time.Hour, 0},                        // an engine still loading its model
		{Server{status: 503}, 10 * time.Minute, 6 * time.Second}, // it may be one, still loading
		{Server{status: 503}, 2 * time.Hour, seldom},
		{Server{status: 404}, 0, 3 * time.Second}, // a web site
		{Server{status: 404}, 8 * time.Second, 4 * time.Second},
		{Server{status: 404}, time.Hour, seldom},
		{Server{}, 0, 3 * time.Second}, // it speaks something else
		{Server{}, time.Minute, time.Minute},
		{Server{}, 24 * time.Hour, hardly},
	} {
		if got := leave(c.s, c.age); got != c.want {
			t.Errorf("%+v after %v: %v, want %v", c.s, c.age, got, c.want)
		}
	}
}

// Some servers answer nothing at all while they work. That must not make them disappear, or hold up the others.
func TestAServerTooBusyToSayWhatItIsStaysWhatItWas(t *testing.T) {
	t.Parallel()
	o := Options{Skip: others(t), Wait: 200 * time.Millisecond}
	hold := make(chan struct{})
	var busy atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if busy.Load() {
			<-hold
		}
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"data":[{"id":"m"}]}`)
	}))
	defer srv.Close()
	defer close(hold)
	var f Finder
	if s, ok := f.sees(t, o, portOf(srv)); !ok || s.Mute() {
		t.Fatalf("%v %+v", ok, s)
	}
	busy.Store(true)
	f.mu.Lock()
	f.at[portOf(srv)].next = time.Time{} // time to ask it what it is again
	f.mu.Unlock()
	began := time.Now()
	if s, ok := f.sees(t, o, portOf(srv)); !ok || time.Since(began) > 2*time.Second {
		t.Errorf("after %v: %v %+v", time.Since(began), ok, s)
	}
	for began := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		s, ok := f.sees(t, o, portOf(srv))
		if !ok {
			t.Fatal("it disappeared")
		}
		if s.Mute() {
			if s.Load == nil || s.Load.Running != s.Load.Slots {
				t.Errorf("it has room for more: %+v", s.Load)
			}
			break
		}
		if time.Since(began) > 8*time.Second {
			t.Fatal("nobody noticed that it doesn't answer")
		}
	}
}

// A program that takes a connection and says nothing is asked a few times, and then hardly ever: some keep every
// connection they were ever given.
func TestAProgramThatSaysNothingIsHardlyAsked(t *testing.T) {
	asks, age := 0, time.Duration(0)
	for age < 24*time.Hour {
		asks++
		age += max(leave(Server{}, age), 4*time.Second) // the agent looks every four seconds
	}
	if asks > 40 {
		t.Errorf("asked %d times in a day", asks)
	}
	t.Log(asks, "times in the first day")
}

func TestStoppingALookStopsIt(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := new(Finder).Find(ctx, Options{Skip: others(t)}); err != nil {
		t.Error(err)
	}
}

package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
	"github.com/hfeixas/inferyard/internal/detect"
)

// restart stops the yard's gateway and starts another in its place, as an update does. Whoever connects in between is kept
// waiting, as systemd's socket does it, or refused.
func (y *yard) restart(down time.Duration) {
	y.t.Helper()
	at := strings.TrimPrefix(y.url, "http://")
	y.stop()
	time.Sleep(down)
	g, _, err := New(y.dir, "test", slog.New(slog.DiscardHandler))
	if err != nil {
		y.t.Fatal(err)
	}
	var l net.Listener
	for range 100 {
		if l, err = net.Listen("tcp", at); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		y.t.Fatal(err)
	}
	y.serve(g, l)
}

func (y *yard) say(model string) (status int, by, text string) {
	for until := time.Now().Add(20 * time.Second); ; {
		req, _ := http.NewRequest("POST", y.url+"/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]}`, model)))
		req.Header.Set("Authorization", "Bearer "+y.key)
		res, err := http.DefaultClient.Do(req)
		if err != nil && time.Now().Before(until) { // nobody listens for a moment: a tool tries again
			time.Sleep(5 * time.Millisecond)
			continue
		} else if err != nil {
			return 0, "", err.Error()
		}
		defer res.Body.Close()
		all, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header.Get("X-Inferyard-Machine"), string(all)
	}
}

func TestARestartRefusesNobody(t *testing.T) {
	y := newYard(t)
	answer := func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`)
	}
	var paid atomic.Int32
	y.engine("a", []string{"big"}, 0, answer)
	y.engine("cloud", []string{"dear"}, 0, func(w http.ResponseWriter, r *http.Request) { paid.Add(1); answer(w, r) })
	y.g.store.SetAlias(Alias{Name: "work", Targets: []string{"big", "dear"}})
	y.g.store.SetAlias(Alias{Name: "any", Targets: []string{"auto"}})

	for round := range 3 {
		var wg sync.WaitGroup
		over := make(chan struct{})
		var asked atomic.Int32
		for _, name := range []string{"work", "big", "any", "a/big"} {
			wg.Go(func() {
				for {
					select {
					case <-over:
						return
					default:
					}
					asked.Add(1)
					if status, by, text := y.say(name); status != 200 || by != "a" {
						t.Errorf("round %d, %s: %d from %q: %s", round, name, status, by, text)
						return
					}
				}
			})
		}
		time.Sleep(100 * time.Millisecond) // requests are running when it stops
		began := time.Now()
		y.restart(300 * time.Millisecond)
		if status, _, text := y.say("work"); status != 200 {
			t.Errorf("the first after the restart: %d %s", status, text)
		}
		if took := time.Since(began); took > 5*time.Second {
			t.Errorf("answered again only after %v", took)
		}
		close(over)
		wg.Wait()
		if asked.Load() < 8 {
			t.Errorf("only %d were asked", asked.Load())
		}
	}
	if n := paid.Load(); n > 0 {
		t.Errorf("%d went to the cloud while the first choice was on its way back", n)
	}
}

func TestOnlyWhatWasHereIsWaitedFor(t *testing.T) {
	y := newYard(t)
	answer := func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	}
	y.engine("stays", []string{"near"}, 0, answer)
	y.g.store.SetAlias(Alias{Name: "either", Targets: []string{"near", "far"}})
	y.g.store.Join("gone", strings.Repeat("k", 50))
	y.g.fleet.mu.Lock()
	y.g.fleet.machines["gone"] = &machine{last: time.Now().Add(-time.Hour)}
	y.g.fleet.machines["gone"].Servers = y.g.fleet.machines["stays"].Servers
	y.g.fleet.mu.Unlock()
	if err := y.g.fleet.remember(); err != nil {
		t.Fatal(err)
	}
	y.restart(0)
	quick := func(what, model string, want int) {
		t.Helper()
		began := time.Now()
		if status, _, text := y.say(model); status != want || time.Since(began) > 4*time.Second {
			t.Errorf("%s: %d after %v: %s", what, status, time.Since(began), text)
		}
	}
	quick("a model that nobody ever had", "nonsense", 404)
	quick("a name with a choice that is on its way", "either", 200)

	res, all := y.send("GET", "/v1/models", "")
	if res.StatusCode != 200 || !strings.Contains(all, `"near"`) {
		t.Error("the list after a restart:", all)
	}
	var fleet struct {
		Machines []struct {
			ID     string
			Online bool
			Seen   time.Time
		}
	}
	_, all = y.send("GET", "/api/fleet", "")
	json.Unmarshal([]byte(all), &fleet)
	for _, m := range fleet.Machines {
		if m.ID == "gone" && (m.Online || time.Since(m.Seen) < 59*time.Minute || time.Since(m.Seen) > 61*time.Minute) {
			t.Errorf("a machine that left an hour before the restart: %+v", m)
		}
	}
	if len(fleet.Machines) != 2 {
		t.Error(all)
	}

	// While one is on its way, only what needs it waits. It never comes: the wait has an end, and what is said is why.
	f := y.g.fleet
	far := detect.Server{Port: 1, Engine: "vllm", State: detect.Ready, Models: []detect.Model{{ID: "far", Loaded: true, Kind: "chat"}}}
	f.mu.Lock()
	f.machines["late"] = &machine{Report: agent.Report{Name: "late", Servers: []detect.Server{far}}, due: true}
	f.due = time.Now().Add(2 * time.Second)
	f.mu.Unlock()
	began := time.Now()
	quick("a model that nobody ever had, while a machine is away", "nonsense", 404)
	quick("a name whose first choice is here", "either", 200)
	if took := time.Since(began); took > time.Second {
		t.Errorf("they waited %v for a machine they don't need", took)
	}
	status, _, text := y.say("late/far")
	if took := time.Since(began); status != 503 || !strings.Contains(text, "can't be reached") || took < 1900*time.Millisecond || took > 4*time.Second {
		t.Errorf("one that never comes back: %d after %v: %s", status, took, text)
	}
}

// Those who had connected when the gateway was told to stop, and hadn't asked yet, are answered all the same. Nobody else
// can: the connection is this program's.
func TestAConnectionJustOpenedIsAnswered(t *testing.T) {
	y := newYard(t)
	at := strings.TrimPrefix(y.url, "http://")
	var conns []net.Conn
	for range 40 {
		c, err := net.Dial("tcp", at)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		conns = append(conns, c)
	}
	silent, err := net.Dial("tcp", at) // one that never asks must not hold the stop up for long
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	time.Sleep(100 * time.Millisecond)
	began, over := time.Now(), make(chan struct{})
	go func() { y.stop(); close(over) }()
	time.Sleep(100 * time.Millisecond)
	if c, err := net.Dial("tcp", at); err == nil {
		c.Close()
		t.Error("it still takes new connections after it was told to stop")
	}
	lost := 0
	for _, c := range conns {
		c.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprint(c, "GET /health HTTP/1.1\r\nHost: x\r\n\r\n")
	}
	for _, c := range conns {
		if all, err := io.ReadAll(c); err != nil || !strings.HasPrefix(string(all), "HTTP/1.1 200") {
			lost++
		}
	}
	if lost > 0 {
		t.Errorf("%d of %d who had connected were cut off", lost, len(conns))
	}
	<-over
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("stopping took %s for one that never asked anything", took)
	}
}

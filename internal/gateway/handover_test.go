package gateway

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

// next starts a second gateway in the yard's place while the first finishes what it is writing, as an update does.
func (y *yard) next() (over chan struct{}) {
	y.t.Helper()
	left, stop := make(chan struct{}), y.stop
	over = make(chan struct{})
	y.g.Finish, y.g.Left = 20*time.Second, func() { close(left) }
	go func() { stop(); close(over) }()
	select {
	case <-left:
	case <-time.After(3 * time.Second):
		y.t.Fatal("the old gateway doesn't let the next one start")
	}
	g, _, err := New(y.dir, "next", slog.New(slog.DiscardHandler))
	if err != nil {
		y.t.Fatal(err)
	}
	l, err := net.Listen("tcp", strings.TrimPrefix(y.url, "http://"))
	if err != nil {
		y.t.Fatal(err)
	}
	y.serve(g, l)
	return over
}

func TestAnAnswerIsFinishedWhileTheNextGatewayWorks(t *testing.T) {
	y := newYard(t)
	slow := make(chan struct{})
	finish := sync.OnceFunc(func() { close(slow) })
	defer finish()
	begun := make(chan struct{}, 8)
	price := &detect.Price{Rates: detect.Rates{Read: 1, Written: 10}}
	y.shape = func(s *detect.Server) { s.Models[0].Price, s.Load = price, &detect.Load{Slots: 1} }
	y.engine("cloud", []string{"dear"}, 1, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"stream":true`) {
			fmt.Fprint(w, `{"choices":[{"message":{"content":"quick"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"first"}}]}`+"\n\n")
		w.(http.Flusher).Flush()
		begun <- struct{}{}
		<-slow
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":" and last"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":100}}`+"\n\ndata: [DONE]\n\n")
	})
	req, _ := http.NewRequest("POST", y.url+"/v1/chat/completions", strings.NewReader(`{"model":"dear","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+y.key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := bufio.NewReader(res.Body)
	if first, err := lines.ReadString('\n'); err != nil || !strings.Contains(first, "first") {
		t.Fatal(first, err)
	}
	<-begun
	time.Sleep(200 * time.Millisecond) // until the agent has opened another connection for the one in use

	old := y.g
	over := y.next()
	began := time.Now()
	if status, _, said := y.say("dear"); status != 200 || !strings.Contains(said, "quick") {
		t.Fatalf("the next gateway doesn't answer while the old one finishes: %d %s", status, said)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("the next gateway had to wait %s for the machine", took)
	}
	select {
	case <-over:
		t.Fatal("the old gateway didn't wait for its answer")
	default:
	}
	finish()
	rest, err := io.ReadAll(lines)
	if err != nil || !strings.Contains(string(rest), "and last") || !strings.Contains(string(rest), "[DONE]") {
		t.Fatalf("the answer was cut: %v %s", err, rest)
	}
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		t.Error("the old gateway stays after its last answer")
	}

	// What the old one still used is counted by the next, once, also after another start.
	sums := func(g *Gateway) (n int, cost Money) {
		for _, r := range g.ledger.latest(100, func(Record) bool { return true }) {
			if r.In == 1000 {
				n++
				cost += r.Cost
			}
		}
		return
	}
	for until := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if n, cost := sums(y.g); n == 1 && cost == 2_000_000 {
			break
		} else if time.Now().After(until) {
			t.Fatalf("the next gateway has %d such requests at %v, and the old one %d", n, cost, len(old.ledger.all))
		}
	}
	y.restart(0)
	if n, _ := sums(y.g); n != 1 {
		t.Errorf("after another start there are %d", n)
	}
	if files, _ := os.ReadDir(lateIn(y.dir)); len(files) > 0 {
		t.Errorf("%d files were left", len(files))
	}
}

// A request that still waits for its turn when the gateway is replaced gets it all the same.
func TestAWaitingRequestIsAnsweredByTheOldGateway(t *testing.T) {
	y := newYard(t)
	slow := make(chan struct{})
	finish := sync.OnceFunc(func() { close(slow) })
	defer finish()
	begun := make(chan struct{}, 8)
	y.engine("a", []string{"big"}, 1, func(w http.ResponseWriter, r *http.Request) {
		begun <- struct{}{}
		<-slow
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`)
	})
	if err := y.g.store.SetLimits(machineScope(y.g.fleet.backends()[0].machine), Rule{Name: "a", Limits: Limits{AtOnce: 1}}); err != nil {
		t.Fatal(err)
	}
	said := make(chan string, 2)
	ask := func() { status, _, text := y.say("big"); said <- fmt.Sprint(status, " ", text) }
	go ask()
	<-begun
	go ask()
	for until := time.Now().Add(3 * time.Second); y.g.asking.Load() < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("the second request didn't come")
		}
	}
	time.Sleep(100 * time.Millisecond)
	y.next()
	time.Sleep(500 * time.Millisecond)
	finish()
	for range 2 {
		select {
		case got := <-said:
			if !strings.HasPrefix(got, "200") {
				t.Error(got)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no answer")
		}
	}
	var kept map[string]json.RawMessage
	if data, err := os.ReadFile(y.g.fleet.path); err != nil || json.Unmarshal(data, &kept) != nil || len(kept) != 1 {
		t.Error("the machines weren't kept", err)
	}
}

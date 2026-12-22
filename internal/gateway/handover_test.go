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
	"path/filepath"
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

// What a running answer may cost stays held back while the next gateway takes over, or an update would be a way past a limit.
func TestARunningAnswerIsHeldBackByTheNextGateway(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	slow, begun := make(chan struct{}), make(chan struct{}, 8)
	finish := sync.OnceFunc(func() { close(slow) })
	defer finish()
	y.shape = func(s *detect.Server) { s.Models[0].Price = &detect.Price{Rates: detect.Rates{Read: 1, Written: 10}} }
	y.engine("cloud", []string{"dear"}, 8, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(body(r), "wait") {
			sse(w, hello)
			begun <- struct{}{}
			<-slow
		}
		sse(w, hello, stop, used, "[DONE]")
	})
	key := y.g.store.Keys()[0]
	if err := y.g.store.SetKey(key.ID, key.Name, Limits{Money: 600_000_000}); err != nil { // room for one of these at a time
		t.Fatal(err)
	}
	ask := func(text string) (int, string) {
		res, said := y.post("/v1/chat/completions", `{"model":"dear","stream":true,"max_tokens":50000,"messages":[{"role":"user","content":"`+text+`"}]}`)
		return res.StatusCode, said
	}
	first := make(chan int, 1)
	go func() { status, _ := ask("wait"); first <- status }()
	<-begun
	over := y.next()
	for until := time.Now().Add(goneQuiet + 1500*time.Millisecond); time.Now().Before(until); { // it goes on saying so
		if status, said := ask("hi"); status != 429 || !strings.Contains(said, "has running may cost the rest of its $0.60") {
			t.Fatalf("an update let it past the limit: %d %s", status, said)
		}
		time.Sleep(700 * time.Millisecond)
	}
	if u, _ := y.g.gate.today(keyScope(key.ID)); u.Now != 1 {
		t.Errorf("the page says that %d are running", u.Now)
	}
	finish()
	if status := <-first; status != 200 {
		t.Fatal(status)
	}
	<-over
	within(t, 5*time.Second, "room for the next", func() bool { status, _ := ask("hi"); return status == 200 })
	if u := y.settled(key.ID); u.Requests != 2 || u.Money == 0 {
		t.Errorf("%+v", u)
	}
	if files, _ := os.ReadDir(lateIn(y.dir)); len(files) > 0 {
		t.Errorf("%d files were left", len(files))
	}
}

// One that crashed after an update says nothing any more, and what it ran isn't held back for ever.
func TestACrashedGatewayHoldsNothingBack(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	key := y.g.store.Keys()[0].ID
	at := filepath.Join(lateIn(y.dir), "x"+running)
	if err := os.MkdirAll(lateIn(y.dir), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(n int) {
		data, _ := json.Marshal(map[string]load{keyScope(key): {n, 100 * n, 0, Money(n)}})
		if err := replace(at, data); err != nil {
			t.Fatal(err)
		}
	}
	runs := func() int { u, _ := y.g.gate.today(keyScope(key)); return u.Now }
	write(3)
	within(t, 3*time.Second, "three are counted", func() bool { return runs() == 3 })
	write(1)
	within(t, 3*time.Second, "one is left", func() bool { return runs() == 1 })
	if own := y.g.gate.runs(); len(own) > 0 {
		t.Errorf("it takes them for its own: %+v", own)
	}
	began := time.Now()
	within(t, 9*time.Second, "it is given up", func() bool { return runs() == 0 })
	if quiet := time.Since(began); quiet < 3*time.Second {
		t.Errorf("it was given up after %s", quiet)
	}
	y.settled(key)
	if _, err := os.Stat(at); err == nil {
		t.Error("its file is still there")
	}
}

// A request that was still being sent when the gateway was replaced is the old one's to answer, and it needs a connection.
func TestARequestThatComesAtTheVeryEndIsAnswered(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.engine("a", []string{"big"}, 4, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`)
	})
	c, err := net.Dial("tcp", strings.TrimPrefix(y.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "POST /v1/chat/completions HTTP/1.1\r\nHost: x\r\n")
	time.Sleep(100 * time.Millisecond) // until the server has it
	over := y.next()
	ask := `{"model":"big","messages":[{"role":"user","content":"hi"}]}`
	began := time.Now()
	fmt.Fprintf(c, "Authorization: Bearer %s\r\nContent-Length: %d\r\n\r\n%s", y.key, len(ask), ask)
	c.SetReadDeadline(time.Now().Add(15 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if said, _ := io.ReadAll(res.Body); res.StatusCode != 200 || time.Since(began) > 2*time.Second {
		t.Fatalf("%d after %s: %s", res.StatusCode, time.Since(began), said)
	}
	select {
	case <-over:
	case <-time.After(3 * time.Second):
		t.Error("the old gateway stays")
	}
}

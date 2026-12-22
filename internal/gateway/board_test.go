package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func (y *yard) rule(id string, l Limits) {
	y.t.Helper()
	if err := y.g.store.SetLimits(id, Rule{Name: id, Limits: l}); err != nil {
		y.t.Fatal(err)
	}
}

func model(name string) string { return strings.Replace(ask, `"m"`, `"`+name+`"`, 1) }

func (y *yard) last() Record {
	return y.g.ledger.latest(1, func(Record) bool { return true })[0]
}

func TestAMachinesLimitMakesRequestsWaitTheirTurn(t *testing.T) {
	y := newYard(t)
	var now, most atomic.Int32
	y.engine("box", []string{"m", "n"}, 50, func(w http.ResponseWriter, r *http.Request) {
		k := now.Add(1)
		for m := most.Load(); k > m && !most.CompareAndSwap(m, k); m = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		now.Add(-1)
		spends(10, 0, 5, 0)(w, r)
	})
	id := y.g.store.Keys()[0].ID
	for _, on := range []string{machineScope("box"), modelScope("M"), everything} {
		most.Store(0)
		y.rule(on, Limits{AtOnce: 2})
		if on == everything {
			y.g.gate.wait = 5 * time.Second // a key's requests are turned away after a moment, not kept
		}
		got, said := y.together(40, ask)
		if got[200] != 40 || most.Load() != 2 {
			t.Fatalf("%s: %d ran at once, answers %v %v", on, most.Load(), got, said)
		}
		y.settled(id)
		y.rule(on, Limits{})
	}
	// The log says that they waited, and that isn't taken for the model's own time.
	waited := y.g.ledger.latest(200, func(r Record) bool { return len(r.Path) > 0 && strings.Contains(r.Path[0].What, "waited its turn") })
	if len(waited) < 60 || waited[0].Before == 0 {
		t.Fatalf("%d waited: %+v", len(waited), waited)
	}
}

func TestWaitingInLineIsNotBeingStuck(t *testing.T) {
	y := newYard(t)
	y.g.health.patience, quietFor = 200*time.Millisecond, 50*time.Millisecond
	defer func() { quietFor = 15 * time.Second }()
	free := make(chan struct{})
	y.engine("box", []string{"m"}, 50, func(w http.ResponseWriter, r *http.Request) {
		sse(w, hello)
		<-free
		sse(w, stop, used, "[DONE]")
	})
	y.rule(machineScope("box"), Limits{AtOnce: 1})
	stream := strings.Replace(ask, `{`, `{"stream":true,`, 1)
	go y.post("/v1/chat/completions", stream)
	within(t, time.Second, "the first is running", func() bool { u, _ := y.g.gate.today(machineScope("box")); return u.Now == 1 })

	// One that leaves the line leaves nothing behind.
	ctx, leave := context.WithCancel(t.Context())
	left, _ := http.NewRequestWithContext(ctx, "POST", y.url+"/v1/chat/completions", strings.NewReader(stream))
	left.Header.Set("Authorization", "Bearer "+y.key)
	res, err := http.DefaultClient.Do(left) // answered at once, with a word that we are still here
	if err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(res.Body).ReadString('\n'); !strings.HasPrefix(line, ": still working") {
		t.Fatal(line)
	}
	time.Sleep(600 * time.Millisecond) // three times as long as a stuck server is given
	if why := y.g.health.resting("box:" + strconv.Itoa(y.g.fleet.backends()[0].port) + " m"); why != "" {
		t.Fatal("a server was called stuck while requests waited for it: ", why)
	}
	leave()
	res.Body.Close()
	within(t, time.Second, "it left the line", func() bool { y.g.gate.mu.Lock(); defer y.g.gate.mu.Unlock(); return len(y.g.gate.line) == 0 })
	close(free)
	y.settled(y.g.store.Keys()[0].ID)
}

func TestAFullOrSpentServerIsPassedOver(t *testing.T) {
	y := newYard(t)
	free := make(chan struct{})
	y.engine("first", []string{"big"}, 50, func(w http.ResponseWriter, r *http.Request) { <-free; spends(500, 0, 600, 0)(w, r) })
	y.engine("second", []string{"small"}, 50, spends(10, 0, 5, 0))
	y.g.store.SetAlias(Alias{Name: "work", Targets: []string{"big", "small"}, Spill: true})
	y.rule(modelScope("big"), Limits{AtOnce: 1})
	done := make(chan string)
	go func() {
		res, _ := y.post("/v1/chat/completions", model("work"))
		done <- res.Header.Get("X-Inferyard-Machine")
	}()
	within(t, time.Second, "the first is running", func() bool { u, _ := y.g.gate.today(modelScope("big")); return u.Now == 1 })
	other := make(chan string, 1)
	go func() {
		res, _ := y.post("/v1/chat/completions", model("work"))
		other <- res.Header.Get("X-Inferyard-Machine")
	}()
	select {
	case at := <-other:
		if at != "second" {
			t.Fatal("it went to ", at)
		}
	case <-time.After(5 * time.Second):
		close(free)
		t.Fatal("it waited, with another free")
	}
	if r := y.last(); len(r.Path) != 1 || r.Path[0].What != "was passed over. big already has 1 request running." {
		t.Fatalf("%+v", r.Path)
	}
	close(free)
	if at := <-done; at != "first" {
		t.Fatal(at)
	}

	// A day's tokens used up: the next choice answers, and the tool never knows. Asked for by its own name, it says why not.
	y.rule(modelScope("big"), Limits{})
	y.rule(machineScope("first"), Limits{Tokens: 1000})
	y.g.store.SetAlias(Alias{Name: "work", Targets: []string{"big", "small"}})
	if res, body := y.post("/v1/chat/completions", model("work")); res.Header.Get("X-Inferyard-Machine") != "second" {
		t.Fatal(res.StatusCode, body)
	}
	if r := y.last(); len(r.Path) != 1 || r.Path[0].What != "was passed over. first has used its tokens for today." || r.Limit != "" {
		t.Fatalf("%+v", r)
	}
	res, body := y.post("/v1/chat/completions", model("big"))
	if wait, _ := strconv.Atoi(res.Header.Get("Retry-After")); res.StatusCode != 429 || wait < 1 || !strings.Contains(body, "first has used its 1,000 tokens for today. It starts again at 00:00") || !strings.Contains(body, "insufficient_quota") {
		t.Fatal(res.StatusCode, res.Header, body)
	}
	if u, _ := y.g.gate.today(machineScope("first")); u.Refused != 1 || u.Tokens != 1100 || u.Requests != 1 {
		t.Fatalf("%+v", u)
	}
	for _, m := range y.g.fleet.view() {
		if spent := m.Servers[0].Models[0].Spent; (m.ID == "first") != (spent != "") {
			t.Errorf("%s: %q", m.ID, spent)
		}
	}
}

func TestOneLimitForEverything(t *testing.T) {
	y := newYard(t)
	var paid atomic.Int32
	y.engine("box", []string{"m"}, 50, spends(30, 20, 100, 100*time.Millisecond))
	y.engine("cloud", []string{"big"}, 0, func(w http.ResponseWriter, r *http.Request) { paid.Add(1); spends(30, 20, 100, 0)(w, r) })
	_, second, err := y.g.store.AddKey("second", Limits{})
	if err != nil {
		t.Fatal(err)
	}
	y.g.gate.wait = 50 * time.Millisecond
	y.rule(everything, Limits{Tokens: 1000, Cloud: new(int)})
	mine := y.key
	for i := range 12 {
		y.key = []string{mine, second}[i%2]
		y.together(20, ask)
	}
	u, _ := y.g.gate.today(everything)
	if u.Tokens < 1000 || u.Tokens > 1110 {
		t.Fatalf("a limit of 1,000 tokens for two keys together ended at %d", u.Tokens)
	}
	if res, body := y.post("/v1/chat/completions", ask); res.StatusCode != 429 || !strings.Contains(body, "This gateway has used its 1,000 tokens for today.") {
		t.Fatal(res.StatusCode, body)
	}
	y.rule(everything, Limits{Cloud: new(int)})
	if res, body := y.post("/v1/chat/completions", model("big")); res.StatusCode != 403 || !strings.Contains(body, "this gateway may not use clouds") || paid.Load() != 0 {
		t.Fatal(res.StatusCode, body, paid.Load())
	}
}

func TestEachKeysLimitUnlessItHasItsOwn(t *testing.T) {
	y := newYard(t)
	y.g.gate.wait = 0
	y.engine("box", []string{"m"}, 50, spends(100, 0, 100, 0))
	y.rule(eachKey, Limits{Tokens: 150, PerMinute: 100})
	id := y.g.store.Keys()[0].ID
	for _, c := range []struct {
		own  int
		want int // how many of six more are answered, at 200 tokens each
	}{{0, 1}, {500, 2}, {none, 6}} { // its own counts from what it has used: 200, then 600
		y.limited(Limits{Tokens: c.own})
		n := 0
		for range 6 {
			if res, _ := y.post("/v1/chat/completions", ask); res.StatusCode == 200 {
				n++
			}
			y.settled(id)
		}
		if n != c.want {
			t.Errorf("own %d: %d answered, want %d", c.own, n, c.want)
		}
	}
	if y.g.store.Keys()[0].any() {
		t.Error("a key without limits is taken for one with")
	}
}

func TestSoManyAMinute(t *testing.T) {
	y := newYard(t)
	y.g.gate.wait = 0
	y.engine("box", []string{"m"}, 50, spends(10, 0, 5, 0))
	at, ahead := time.Now(), new(atomic.Int64)
	y.g.gate.mu.Lock()
	y.g.gate.now = func() time.Time { return at.Add(time.Duration(ahead.Load())) }
	y.g.gate.mu.Unlock()
	y.limited(Limits{PerMinute: 5})
	got, said := y.together(20, ask)
	if got[200] != 5 || got[429] != 15 || !strings.Contains(said[0], "This key may start 5 requests a minute, and it has. Ask again in 60 seconds.") {
		t.Fatal(got, said[0])
	}
	ahead.Store(int64(59 * time.Second))
	if res, body := y.post("/v1/chat/completions", ask); res.StatusCode != 429 || res.Header.Get("Retry-After") != "1" {
		t.Fatal(res.StatusCode, res.Header, body)
	}
	ahead.Store(int64(61 * time.Second))
	if res, body := y.post("/v1/chat/completions", ask); res.StatusCode != 200 {
		t.Fatal(body)
	}

	// At a machine they wait for the minute to pass instead.
	y.limited(Limits{})
	y.rule(machineScope("box"), Limits{PerMinute: 1})
	answered := make(chan int, 1)
	go func() { res, _ := y.post("/v1/chat/completions", ask); answered <- res.StatusCode }()
	select {
	case <-answered:
		t.Fatal("it didn't wait")
	case <-time.After(300 * time.Millisecond):
	}
	ahead.Store(int64(122 * time.Second))
	select {
	case code := <-answered:
		if code != 200 {
			t.Fatal(code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("it waited for longer than a minute")
	}
}

func TestTheBoard(t *testing.T) {
	y := newYard(t)
	y.engine("box", []string{"M-Large"}, 4, spends(10, 0, 5, 0))
	as := []string{"Authorization", "Bearer " + y.own.Admin}
	for _, bad := range []string{`{"id":"all","tokens":-1}`, `{"id":"all","until":"2030-01-01T00:00:00Z"}`, `{"id":"model x","cloud":3}`, `{"id":"machine ","tokens":3}`, `{"id":"key x","tokens":3}`, `{"tokens":3}`, `{"id":"each","models":["m"]}`, `{"id":"all","perMinute":10001}`, `nonsense`} {
		if res, body := y.send("PUT", "/api/limits", bad, as...); res.StatusCode != 400 || body == "" {
			t.Error(bad, res.StatusCode, body)
		}
	}
	for _, good := range []string{`{"id":"all","tokens":5000,"cloud":0}`, `{"id":"each","atOnce":3}`, `{"id":"model m-large","name":"M-Large","perMinute":30}`, `{"id":"model gone","name":"Gone","tokens":9}`, `{"id":"machine box","name":"box","atOnce":2}`} {
		if res, body := y.send("PUT", "/api/limits", good, as...); res.StatusCode != 204 {
			t.Error(good, res.StatusCode, body)
		}
	}
	y.g.gate.remember(Record{At: time.Now().AddDate(0, 0, -2), Key: y.g.store.Keys()[0].ID, Model: "M-Large", Machine: "box", Place: "box:1", In: 700, Cached: 200, Out: 34})
	y.g.gate.remember(Record{At: time.Now().AddDate(0, 0, -9), Model: "M-Large", Machine: "box", Place: "box:1", In: 90000})
	if res, _ := y.send("GET", "/api/limits", ""); res.StatusCode != 401 {
		t.Error("a tool's key reads the limits", res.StatusCode)
	}
	y.post("/v1/chat/completions", model("m-large"))
	y.settled(y.g.store.Keys()[0].ID)
	_, body := y.send("GET", "/api/limits", "", as...)
	var got struct {
		All              Row
		Each             Limits
		Keys             []KeyView
		Machines, Models []Row
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.All.Tokens != 5000 || *got.All.Cloud != 0 || got.Each.AtOnce != 3 || len(got.Keys) != 1 || len(got.Machines) != 1 || len(got.Models) != 2 {
		t.Fatal(body)
	}
	gone, large, box := got.Models[0], got.Models[1], got.Machines[0]
	if gone.Name != "Gone" || gone.Here || large.Name != "M-Large" || !large.Here || large.PerMinute != 30 || large.Use.Requests != 1 || large.Use.Tokens != 15 || large.Use.Busiest != 534 || large.Use.Peak != 1 || box.AtOnce != 2 || box.Use.Tokens != 15 || got.All.Use.Busiest != 534 {
		t.Fatal(body)
	}
	// Taken away again, and gone with its machine.
	y.send("PUT", "/api/limits", `{"id":"model gone"}`, as...)
	y.send("DELETE", "/api/machines/box", "", as...)
	if left := y.g.store.Limits(); len(left) != 3 {
		t.Error(left)
	}
}

func TestUsageOverTime(t *testing.T) {
	here := time.FixedZone("half past", 5*3600+1800)
	now := time.Date(2026, 12, 21, 20, 47, 13, 0, here)
	for _, c := range []struct {
		hours, n int
		last     time.Time
	}{{1, 31, time.Date(2026, 12, 21, 20, 46, 0, 0, here)}, {24, 49, time.Date(2026, 12, 21, 20, 30, 0, 0, here)}, {168, 57, time.Date(2026, 12, 21, 18, 0, 0, 0, here)}, {720, 31, time.Date(2026, 12, 21, 0, 0, 0, 0, here)}} {
		var all []Record
		for i := range 500 {
			all = append(all, Record{At: now.Add(-time.Duration(i) * time.Duration(c.hours) * time.Hour / 500), In: 10, Cached: 4, Out: 1, Status: []int{200, 429}[i%2]})
		}
		s, sum := overTime(all, c.hours, now), Stretch{}
		for _, x := range s {
			sum.Requests, sum.Failed, sum.Cached, sum.Fresh, sum.Out = sum.Requests+x.Requests, sum.Failed+x.Failed, sum.Cached+x.Cached, sum.Fresh+x.Fresh, sum.Out+x.Out
		}
		if len(s) != c.n || !s[c.n-1].At.Equal(c.last) || sum.Requests != 500 || sum.Failed != 250 || sum.Cached != 2000 || sum.Fresh != 3000 || sum.Out != 500 {
			t.Errorf("%d hours: %d stretches, the last at %v, %+v in all", c.hours, len(s), s[len(s)-1].At.In(here), sum)
		}
	}
}

// A place given up while waiting must not be taken later, when nobody is left to give it back.
func TestAPlaceGivenUpInLineIsNotTaken(t *testing.T) {
	y := newYard(t)
	g, on := y.g.gate, []scope{{id: machineScope("box"), Limits: Limits{AtOnce: 1}, who: "box", name: "box"}}
	first, second, third := g.queue(on, nil), g.queue(on, nil), g.queue(on, nil)
	if first.waiting() || !second.waiting() || !third.waiting() {
		t.Fatal("one at a time, in order")
	}
	second.drop()
	first.drop()
	if !second.waiting() || third.waiting() {
		t.Fatal("the place went to one that had given up")
	}
	third.drop()
	if u, _ := g.today(machineScope("box")); u.Now != 0 {
		t.Fatalf("%d places are still taken", u.Now)
	}
}

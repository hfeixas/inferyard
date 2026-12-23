package gateway

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// The page says how each name is doing, by the same rules that route its requests, and who asks for it.
func TestHowNamesAreDoing(t *testing.T) {
	y := newYard(t)
	hold := make(chan bool)
	y.engine("first", []string{"big"}, 1, func(w http.ResponseWriter, r *http.Request) {
		if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), "wait") {
			<-hold
		}
		spends(10, 0, 5, 0)(w, r)
	})
	y.engine("second", []string{"small"}, 50, spends(10, 0, 5, 0))
	for _, a := range []Alias{{Name: "work", Targets: []string{"big", "small"}, Spill: true}, {Name: "patient", Targets: []string{"big", "small"}},
		{Name: "claude-*", Targets: []string{"small"}}, {Name: "older", Targets: []string{"gone", "small"}}, {Name: "idle", Targets: []string{"gone"}}, {Name: "only", Targets: []string{"big"}}} {
		if err := y.g.store.SetAlias(a); err != nil {
			t.Fatal(err)
		}
	}
	is := func(when, name, state, model, next, why string) {
		t.Helper()
		all, _ := y.g.names()
		n := all[slices.IndexFunc(all, func(n NameView) bool { return n.Name == name })]
		if n.State != state || n.Model != model || n.Next != next || n.Why != why {
			t.Errorf("%s, %s is %q, goes to %q then %q, because %q", when, name, n.State, n.Model, n.Next, n.Why)
		}
		// And what it says is what happens.
		if res, text := y.post("/v1/chat/completions", `{"model":"`+strings.Replace(name, "*", "opus", 1)+`","messages":[]}`); state != nameFull || next != "" {
			if got := y.last().Model; model != "" && got != cmp.Or(next, model) || (res.StatusCode == 200) != (model != "") {
				t.Errorf("%s, %s went to %q with %d: %s", when, name, got, res.StatusCode, text)
			}
		}
	}
	is("at rest", "work", nameReady, "big", "", "")
	is("at rest", "claude-*", nameReady, "small", "", "")
	is("at rest", "older", nameFallback, "small", "", "gone isn't running.")
	is("at rest", "idle", nameDown, "", "", "gone isn't running.")
	all, _ := y.g.names()
	for _, n := range all {
		if want := map[string]int{"work": 1, "claude-*": 1, "older": 1, "idle": 1}[n.Name]; n.Requests != want || n.Name == "idle" && n.Failed != 1 || want > 0 && (len(n.Tools) != 1 || n.Last.IsZero()) {
			t.Errorf("%s was used %+v", n.Name, n.Uses)
		}
	}

	done, waited := make(chan bool), make(chan bool)
	go func() {
		y.post("/v1/chat/completions", `{"model":"big","messages":[{"role":"user","content":"wait"}]}`)
		close(done)
	}()
	within(t, 2*time.Second, "its only place is taken", func() bool { n, _ := y.g.names(); return n[0].Next == "small" })
	is("full", "work", nameReady, "big", "small", "")
	if n, _ := y.g.names(); n[1].State != nameReady {
		t.Errorf("with one running and none waiting it is said to be %q", n[1].State)
	}
	go func() {
		y.post("/v1/chat/completions", `{"model":"patient","messages":[{"role":"user","content":"wait"}]}`)
		close(waited)
	}()
	within(t, 2*time.Second, "one waits", func() bool { n, _ := y.g.names(); return n[1].State == nameFull })
	n, _ := y.g.names()
	big := "first:" + strconv.Itoa(portOf(y, "first")) + " big"
	if n[1].Next != "" || n[1].Now[big] != 1 || len(n[0].Now) != 0 {
		t.Errorf("a name that waits goes on to %q, and its requests are at %v; the other's at %v", n[1].Next, n[1].Now, n[0].Now)
	}
	close(hold)
	<-done
	<-waited
	within(t, 2*time.Second, "nothing is on its way any more", func() bool { n, _ := y.g.names(); return len(n[1].Now) == 0 })

	y.rule(machineScope("first"), Limits{Tokens: 1})
	is("used up", "work", nameFallback, "small", "", "big on first has used its tokens for today.")
	is("used up", "only", nameSpent, "", "", "big on first has used its tokens for today.")
}

func portOf(y *yard, machine string) int {
	for _, b := range y.g.fleet.backends() {
		if b.machine == machine {
			return b.port
		}
	}
	return 0
}

// A name goes back to what it used before with one choice, and its fallbacks are its owner's.
func TestWhatANameUsedBefore(t *testing.T) {
	y := newYard(t)
	set := func(targets ...string) Alias {
		t.Helper()
		if err := y.g.store.SetAlias(Alias{Name: "coding", Targets: targets, Before: "made up"}); err != nil {
			t.Fatal(err)
		}
		return y.g.store.Aliases()[0]
	}
	for _, c := range []struct {
		targets []string
		before  string
	}{{[]string{"a", "b"}, ""}, {[]string{"c", "b"}, "a"}, {[]string{"C", "b", "d"}, "a"}, {[]string{"a", "b"}, "C"}} {
		if a := set(c.targets...); a.Before != c.before || !slices.Equal(a.Targets, c.targets) {
			t.Errorf("%v: before is %q, want %q", c.targets, a.Before, c.before)
		}
	}
}

func TestFindingRequests(t *testing.T) {
	y := newYard(t)
	y.g.store.SetAlias(Alias{Name: "claude-*", Targets: []string{"big"}})
	now := time.Now()
	for i := range 300 { // the failures are older than the latest sixty
		r := Record{At: now.Add(-time.Duration(300-i) * time.Second), Client: "Codex", Asked: "claude-opus", Model: "big", Status: 200, FirstMs: 100 + i, Ms: 500}
		switch {
		case i < 3:
			r.Client, r.Status, r.Error = "Night script", 502, "It said nothing."
		case i == 3:
			r.Status, r.Error = 499, "The client left." // changed its mind: not a failure
		case i == 4:
			r.Asked, r.FirstMs, r.Ms = "big", 90000, 95000
		}
		y.g.ledger.keep(r)
	}
	ask := func(q string) (out struct {
		Total, Failed        int
		Requests             []Record
		Names, Tools, Models []string
	}) {
		res, text := y.send("GET", "/api/requests?"+q, "", y.admin()...)
		if err := json.Unmarshal([]byte(text), &out); err != nil || res.StatusCode != 200 {
			t.Fatal(res.StatusCode, text)
		}
		return out
	}
	if a := ask(""); a.Total != 300 || a.Failed != 3 || len(a.Requests) != 50 || !a.Requests[0].At.After(a.Requests[1].At) || strings.Join(a.Names, ",") != "big,claude-*" || strings.Join(a.Tools, ",") != "Codex,Night script" {
		t.Errorf("%d in all, %d failed, %d sent, names %v, tools %v", a.Total, a.Failed, len(a.Requests), a.Names, a.Tools)
	}
	if a := ask("failed=1"); a.Total != 3 || a.Requests[0].Error != "It said nothing." || len(a.Tools) != 2 {
		t.Errorf("%+v", a)
	}
	if a := ask("sort=first&limit=2"); a.Requests[0].FirstMs != 90000 || a.Requests[1].FirstMs != 399 {
		t.Errorf("%+v", a.Requests)
	}
	if a := ask("sort=slow&limit=2"); a.Requests[0].Ms != 95000 || a.Requests[1].Ms != 500 {
		t.Errorf("%+v", a.Requests)
	}
	year, month, day := now.Date()
	midnight := time.Date(year, month, day, 0, 0, 0, 0, time.Local)
	for _, r := range ask("day=yesterday&limit=200").Requests {
		if !r.At.Before(midnight) || r.At.Before(midnight.AddDate(0, 0, -1)) {
			t.Errorf("%v isn't yesterday", r.At)
		}
	}
	if a := ask("name=claude-*&tool=Codex&from=290"); a.Total != 296 || len(a.Requests) != 6 {
		t.Errorf("%d in all, %d sent", a.Total, len(a.Requests))
	}
	if a := ask("name=nothing"); a.Total != 0 || a.Requests == nil {
		t.Errorf("%+v", a)
	}
	if a := ask("search=NIGHT"); a.Total != 3 || a.Failed != 3 {
		t.Errorf("search by tool and reason: %+v", a)
	}
	if a := ask("search=no-such-request"); a.Total != 0 || a.Requests == nil {
		t.Errorf("search that matches nothing: %+v", a)
	}
	if res, _ := y.send("GET", "/api/requests", "", "Authorization", ""); res.StatusCode != 401 {
		t.Error("without a key:", res.StatusCode)
	}
	y.limited(Limits{Tokens: 1000})
	if _, text := y.send("GET", "/api/requests", ""); !strings.Contains(text, `"total":0`) {
		t.Error("a key with limits reads what others asked:", text)
	}
}

func TestANewModelIsKnownAsNew(t *testing.T) {
	m := &machine{}
	state := detect.Ready
	up := func(ids ...string) []detect.Server {
		s := detect.Server{Port: 8000, State: state}
		for _, id := range ids {
			s.Models = append(s.Models, detect.Model{ID: id, Loaded: true})
		}
		return []detect.Server{s}
	}
	state = "loading" // an agent's first report comes before it has tried what it found
	m.starts(up("old"))
	state = detect.Ready
	m.starts(up("old"))
	m.starts(up("old", "new"))
	if was := m.began["8000 new"]; !m.began["8000 old"].IsZero() || time.Since(was) > time.Second {
		t.Fatal(m.began)
	}
	was := m.began["8000 new"]
	m.starts(up("old", "new"))
	state = "failing"
	m.starts(up("old", "new"))
	state = detect.Ready
	m.starts(up("old", "new"))
	if m.began["8000 new"] != was {
		t.Fatal("it started again without stopping")
	}
	m.starts(up("old"))
	m.starts(up("old", "new"))
	if m.began["8000 new"] == was {
		t.Fatal("a model that came back is as new")
	}
}

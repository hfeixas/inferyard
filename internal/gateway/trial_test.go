package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTheShareOfATrial(t *testing.T) {
	t.Parallel()
	const many = 100_000
	since := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	for _, share := range []int{5, 10, 25, 50} {
		small, large, other := Trial{Share: share, Since: since}, Trial{Share: share + 20, Since: since}, Trial{Share: share, Since: since.Add(time.Hour)}
		got, both := 0, 0
		for i := range uint64(many) {
			if !small.takes(i + 1) {
				continue
			}
			if got++; other.takes(i + 1) {
				both++
			}
			if !large.takes(i + 1) {
				t.Fatalf("conversation %d is in a share of %d, and not in one of %d", i+1, share, share+20)
			}
		}
		if want := many * share / 100; got < want*95/100 || got > want*105/100 {
			t.Errorf("a share of %d got %d of %d", share, got, many)
		}
		if want := got * share / 100; both < want*85/100 || both > want*115/100 {
			t.Errorf("the next trial picks the same conversations: %d of %d, not about %d", both, got, want)
		}
	}
	if whole := (&Trial{Share: 99}); whole.takes(0) {
		t.Error("it took a request that is no conversation")
	}
}

// turn is one more turn of a conversation: what was said before comes with it.
func turn(name string, talk, n int) string {
	said := fmt.Sprintf(`{"role":"user","content":"conversation %d"}`, talk)
	for i := range n {
		said += fmt.Sprintf(`,{"role":"assistant","content":"Hello"},{"role":"user","content":"and %d"}`, i)
	}
	return `{"model":"` + name + `","stream":true,"messages":[` + said + `]}`
}

func (y *yard) compared(name string) (out struct {
	Trial
	Usual, Tried Side
}) {
	y.t.Helper()
	res, body := y.send("GET", "/api/trial?name="+name, "", y.admin()...)
	if res.StatusCode != 200 || json.Unmarshal([]byte(body), &out) != nil {
		y.t.Fatal(res.StatusCode, body)
	}
	return out
}

func TestATrial(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	answer := func(w http.ResponseWriter, r *http.Request) { sse(w, hello, stop, used, "[DONE]") }
	y.engine("one", []string{"old"}, 8, answer)
	y.engine("two", []string{"new"}, 8, answer)
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"old"}})
	ask := func(talk, n int) string {
		res, _ := y.post("/v1/chat/completions", turn("coding", talk, n))
		return res.Header.Get("X-Inferyard-Model")
	}
	for talk := range 20 { // these begin before the trial, and stay where they are
		if at := ask(talk, 0); at != "old" {
			t.Fatal(at)
		}
	}
	if err := y.g.store.SetTrial("coding", &Trial{Model: "new", Share: 50}); err != nil {
		t.Fatal(err)
	}
	const talks = 120
	home, tried := map[int]string{}, 0
	for n := range 3 {
		for talk := range talks {
			at := ask(talk, n)
			if talk < 20 && at != "old" {
				t.Fatalf("conversation %d began before the trial, and went to %s", talk, at)
			}
			if was := home[talk]; was != "" && was != at {
				t.Fatalf("conversation %d went from %s to %s", talk, was, at)
			}
			if home[talk] = at; n == 0 && at == "new" {
				tried++
			}
		}
	}
	if tried < 25 || tried > 75 { // of 100, five times as far off as chance usually takes it
		t.Errorf("a share of half got %d of 100 conversations", tried)
	}
	got := y.compared("coding")
	if got.Tried.Conversations != tried || got.Tried.Requests != 3*tried || got.Usual.Conversations != talks-tried || got.Usual.Requests != 3*(talks-tried) || got.Tried.Failed+got.Usual.Failed+got.Tried.Lost > 0 {
		t.Errorf("%d conversations went to the new one, and the page says %+v", tried, got)
	}
	if got.Tried.Out != 3*3*tried || got.Tried.Name != "new" || got.Usual.Name != "old" {
		t.Errorf("%+v", got.Tried)
	}
	if v, _ := y.g.names(); v[0].State != nameReady || v[0].Idle != "" {
		t.Errorf("%+v", v[0])
	}

	for path, want := range map[string]int{"conversations?trial=coding": tried, "conversations?trial=other": 0, "conversations?name=coding": talks, "requests?trial=coding": 3 * tried, "requests?trial=other": 0} {
		res, body := y.send("GET", "/api/"+path, "", y.admin()...)
		var out struct{ Total int }
		if json.Unmarshal([]byte(body), &out); out.Total != want {
			t.Errorf("%s: %d, not %d. %d", path, out.Total, want, res.StatusCode)
		}
	}

	// A smaller share takes no conversation away from the new model.
	if err := y.g.store.SetTrial("coding", &Trial{Model: "new", Share: 1}); err != nil {
		t.Fatal(err)
	}
	for talk := range talks {
		if at := ask(talk, 3); at != home[talk] {
			t.Fatalf("conversation %d went from %s to %s when the share changed", talk, home[talk], at)
		}
	}
	if again := y.compared("coding"); !again.Since.Equal(got.Since) || again.Share != 1 || again.Tried.Requests != 4*tried {
		t.Errorf("the trial began again: %+v", again)
	}

	// Ended, everyone is back with the usual one.
	if err := y.g.store.SetTrial("coding", nil); err != nil {
		t.Fatal(err)
	}
	for talk := range talks {
		if at := ask(talk, 4); at != "old" {
			t.Fatalf("after the trial, conversation %d went to %s", talk, at)
		}
	}
}

func TestAFailingTrialCostsNobodyAnAnswer(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var asked atomic.Int32
	y.engine("one", []string{"old"}, 8, func(w http.ResponseWriter, r *http.Request) { sse(w, hello, stop, used, "[DONE]") })
	y.engine("two", []string{"new"}, 8, func(w http.ResponseWriter, r *http.Request) { asked.Add(1); http.Error(w, "out of memory", 500) })
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"old"}})
	if err := y.g.store.SetTrial("coding", &Trial{Model: "new", Share: 99}); err != nil {
		t.Fatal(err)
	}
	for talk := range 20 {
		if res, body := y.post("/v1/chat/completions", turn("coding", talk, 0)); res.StatusCode != 200 || !strings.Contains(body, "Hello") || res.Header.Get("X-Inferyard-Model") != "old" {
			t.Fatal(talk, res.StatusCode, body)
		}
	}
	if asked.Load() == 0 {
		t.Fatal("the new model was never asked, so this proves nothing")
	}
	got := y.compared("coding")
	if got.Tried.Lost == 0 || got.Tried.Lost > int(asked.Load()) || got.Tried.Requests > 0 || got.Usual.Requests+got.Tried.Lost != 20 {
		t.Errorf("%d were asked of it: %+v", asked.Load(), got)
	}
	for _, r := range y.g.ledger.latest(20, func(r Record) bool { return r.Trial != "" }) {
		if r.Trial != trialLost || len(r.Path) != 1 || r.Path[0].Model != "new" {
			t.Errorf("%+v", r)
		}
	}
	if v, _ := y.g.names(); v[0].State != nameReady || v[0].Idle != "new on two isn't answering." {
		t.Errorf("the name is %s, and the trial: %q", v[0].State, v[0].Idle)
	}
}

// What the model on trial has no place or no room for goes to the usual one at once, and so does what isn't a conversation.
func TestATrialKeepsNobodyWaiting(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	free := make(chan struct{})
	y.made("one", "vllm", "chat", nil, []string{"old"}, func(w http.ResponseWriter, r *http.Request) { sse(w, hello, stop, "[DONE]") })
	y.made("three", "vllm", "embedding", []string{"embeddings"}, []string{"words"}, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":[{"embedding":[1]}],"usage":{"prompt_tokens":3}}`))
	})
	y.made("two", "vllm", "chat", []string{"chat", "embeddings"}, []string{"new"}, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/embeddings") {
			t.Error("what one model embedded, another can't search")
		}
		if strings.Contains(body(r), "hold") {
			sse(w, hello)
			<-free
		}
		sse(w, hello, stop, "[DONE]")
	})
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"old"}})
	if err := y.g.store.SetTrial("coding", &Trial{Model: "new", Share: 99, Since: time.Unix(0, 0)}); err != nil {
		t.Fatal(err)
	}
	to := func(text string) string {
		res, _ := y.post("/v1/chat/completions", `{"model":"coding","stream":true,"messages":[{"role":"user","content":"`+text+`"}]}`)
		return res.Header.Get("X-Inferyard-Model")
	}
	trial := func(text string) string { // one of the few that aren't in the share would prove nothing
		for i := range 20 {
			if got := fmt.Sprint(text, i); to(got) == "new" {
				return got
			}
		}
		t.Fatal("nothing goes to the new model")
		return ""
	}
	trial("short ")
	y.g.store.SetAlias(Alias{Name: "search", Targets: []string{"words"}})
	if err := y.g.store.SetTrial("search", &Trial{Model: "new", Share: 99}); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		if res, body := y.post("/v1/embeddings", fmt.Sprintf(`{"model":"search","input":"some words %d"}`, i)); res.StatusCode != 200 || res.Header.Get("X-Inferyard-Model") != "words" {
			t.Fatal(res.StatusCode, body)
		}
	}
	if long := strings.Repeat("words that need more room than it has ", 400); to(long) != "old" {
		t.Error("it was sent more than it has room for")
	}
	y.rule(modelScope("new"), Limits{AtOnce: 1})
	held := make(chan string, 1)
	go func() { held <- trial("hold ") }()
	within(t, 5*time.Second, "the new model is full", func() bool { u, _ := y.g.gate.today(modelScope("new")); return u.Now == 1 })
	began := time.Now()
	for i := range 5 {
		if at := to(fmt.Sprint("while it is full ", i)); at != "old" || time.Since(began) > 2*time.Second {
			t.Errorf("it went to %s after %s", at, time.Since(began))
		}
	}
	close(free)
	<-held
}

func TestWhatATrialMayBe(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"old", "spare"}})
	put := func(name, body string) (int, string) {
		res, said := y.send("PUT", "/api/trial?name="+name, body, y.admin()...)
		return res.StatusCode, strings.TrimSpace(said)
	}
	for _, c := range [][3]string{
		{"coding", `{"model":"new"}`, "the share is 1 to 99 of every 100 conversations"},
		{"coding", `{"model":"new","share":100}`, "the share is 1 to 99 of every 100 conversations"},
		{"coding", `{"model":" ","share":10}`, "choose a model to try"},
		{"coding", `{"model":"OLD","share":10}`, "OLD already gets every conversation of coding"},
		{"coding", `{"model":"auto:code","share":10}`, "auto can't be on trial, as it isn't one model"},
		{"writing", `{"model":"new","share":10}`, `there is no name "writing"`},
		{"coding", `null`, "say which model, and its share"},
	} {
		if code, said := put(c[0], c[1]); code != 400 || said != c[2] {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, said)
		}
	}
	if res, _ := y.send("PUT", "/api/trial?name=coding", `{"model":"new","share":10}`); res.StatusCode != 401 && res.StatusCode != 403 {
		t.Error("a tool's key started a trial: ", res.StatusCode)
	}
	if res, _ := y.send("GET", "/api/trial?name=coding", "", y.admin()...); res.StatusCode != 404 {
		t.Error(res.StatusCode)
	}
	on := func() *Trial { return y.g.store.Aliases()[0].Trial }
	if code, said := put("coding", `{"model":"new","share":10,"since":"2999-01-01T00:00:00Z"}`); code != 204 || on() == nil || time.Since(on().Since) > time.Minute || on().Since.After(time.Now()) {
		t.Fatal(code, said, on())
	}
	// Another fallback leaves it as it is, and nobody starts one by changing the models. Another first model ends it.
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"old"}, Trial: &Trial{Model: "sneaked in", Share: 99}})
	if on() == nil || on().Model != "new" || on().Share != 10 {
		t.Fatalf("%+v", on())
	}
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"new", "old"}, Trial: &Trial{Model: "sneaked in", Share: 99}})
	if on() != nil {
		t.Fatalf("%+v", on())
	}
	if v, _ := y.g.names(); v[0].Before != "old" {
		t.Errorf("%+v", v[0])
	}
}

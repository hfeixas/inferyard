package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// limited gives the yard's key limits.
func (y *yard) limited(l Limits) string {
	y.t.Helper()
	id := y.g.store.Keys()[0].ID
	if err := y.g.store.SetKey(id, "tests", l); err != nil {
		y.t.Fatal(err)
	}
	return id
}

// spends is a model server that says each answer read and wrote so much, and takes a moment over it.
func spends(in, cached, out int, takes time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(takes)
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"Hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"prompt_tokens_details":{"cached_tokens":%d}}}`, in, out, cached)
	}
}

// together sends n requests at the same moment and counts the answers by status.
func (y *yard) together(n int, body string) (map[int]int, []string) {
	var mu sync.Mutex
	var all sync.WaitGroup
	got, said, start := map[int]int{}, []string{}, make(chan struct{})
	for range n {
		all.Go(func() {
			<-start
			res, text := y.post("/v1/chat/completions", body)
			mu.Lock()
			defer mu.Unlock()
			if got[res.StatusCode]++; res.StatusCode != 200 {
				said = append(said, text)
			}
		})
	}
	close(start)
	all.Wait()
	return got, said
}

// settled waits for the counts of a key with nothing running: a request is counted just after its answer ends.
func (y *yard) settled(id string) Use {
	y.t.Helper()
	for range 200 {
		if u, _ := y.g.gate.today(keyScope(id)); u.Now == 0 {
			y.g.gate.mu.Lock()
			defer y.g.gate.mu.Unlock()
			for scope, a := range y.g.gate.all {
				if a.now != 0 || a.held != 0 || a.heldCloud != 0 || a.heldMoney != 0 {
					y.t.Fatalf("nothing is running, and still something is held for %s: %+v", scope, a)
				}
			}
			return u
		}
		time.Sleep(10 * time.Millisecond)
	}
	y.t.Fatal("a place was never given back")
	return Use{}
}

const ask = `{"model":"m","messages":[{"role":"user","content":"Hello"}],"max_tokens":100}`

func TestAtOnceHoldsWhenAllAskTogether(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.g.gate.wait = 50 * time.Millisecond
	var now, most atomic.Int32
	free := make(chan struct{})
	y.engine("box", []string{"m"}, 50, func(w http.ResponseWriter, r *http.Request) {
		n := now.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		<-free
		now.Add(-1)
		spends(10, 0, 5, 0)(w, r)
	})
	id := y.limited(Limits{AtOnce: 3})
	go func() { time.Sleep(700 * time.Millisecond); close(free) }()
	got, said := y.together(40, ask)
	if most.Load() != 3 || got[200] != 3 || got[429] != 37 {
		t.Fatalf("%d ran at once, answers %v", most.Load(), got)
	}
	if !strings.Contains(said[0], "This key may have 3 requests running at once, and it has. Ask again when one is done.") {
		t.Fatal(said[0])
	}
	if u := y.settled(id); u.Refused != 37 || u.Requests != 3 {
		t.Fatalf("%+v", u)
	}
	if logged := y.g.ledger.latest(100, func(r Record) bool { return r.Limit != "" }); len(logged) != 1 {
		t.Fatalf("%d refusals are in the log, and one a minute is enough", len(logged))
	}

	// One after the other is never too many, though a client can ask again before we have quite finished with its last one.
	y.g.gate.wait = time.Second
	y.limited(Limits{AtOnce: 1})
	for i := range 50 {
		if res, body := y.post("/v1/chat/completions", ask); res.StatusCode != 200 {
			t.Fatalf("request %d: %s", i, body)
		}
	}
}

func TestADaysTokensHoldWhenAllAskTogether(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.g.gate.wait = 50 * time.Millisecond
	y.engine("box", []string{"m"}, 50, spends(30, 20, 100, 300*time.Millisecond)) // 110 tokens each: what came from a cache is free
	id := y.limited(Limits{Tokens: 1000})
	var u Use
	for range 6 {
		y.together(40, ask)
		u = y.settled(id)
	}
	// The last one let in may finish, so it can end up at most one request over.
	if u.Tokens < 1000 || u.Tokens > 1110 {
		t.Fatalf("a limit of 1,000 tokens ended at %d", u.Tokens)
	}

	res, body := y.post("/v1/chat/completions", ask)
	wait, _ := strconv.Atoi(res.Header.Get("Retry-After"))
	_, ends := y.g.gate.today(keyScope(id))
	if res.StatusCode != 429 || res.Header.Get("X-Should-Retry") != "false" || time.Until(ends).Seconds()-float64(wait) > 5 || wait < 1 ||
		!strings.Contains(body, "This key has used its 1,000 tokens for today. It starts again at 00:00") || !strings.Contains(body, "insufficient_quota") {
		t.Fatal(res.StatusCode, res.Header, body)
	}
	if res, body = y.post("/v1/messages", ask); res.StatusCode != 429 || !strings.Contains(body, `"rate_limit_error"`) {
		t.Fatal(res.StatusCode, body)
	}

	// A restart doesn't forget.
	again, _, err := New(strings.TrimSuffix(y.g.store.path, "/gateway.json"), "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := again.gate.today(keyScope(id)); v.Tokens != u.Tokens || v.Requests != u.Requests {
		t.Fatalf("%+v before a restart, %+v after", u, v)
	}

	// Tomorrow is another day.
	y.g.gate.mu.Lock()
	y.g.gate.now = func() time.Time { return ends.Add(time.Second) }
	y.g.gate.mu.Unlock()
	if res, body = y.post("/v1/chat/completions", ask); res.StatusCode != 200 {
		t.Fatal(body)
	}
}

func TestLeavingEarlyIsNotFree(t *testing.T) {
	y := newYard(t)
	y.engine("box", []string{"m"}, 4, func(w http.ResponseWriter, r *http.Request) {
		for range 30 {
			sse(w, hello)
		}
		<-r.Context().Done()
	})
	id := y.limited(Limits{Tokens: 1_000_000})
	ctx, leave := context.WithCancel(context.Background())
	long := strings.Repeat("word ", 4000)
	req, _ := http.NewRequestWithContext(ctx, "POST", y.url+"/v1/chat/completions", strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"`+long+`"}]}`))
	req.Header.Set("Authorization", "Bearer "+y.key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewReader(res.Body)
	for n := 0; n < 20; {
		line, err := lines.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data:") {
			n++
		}
	}
	leave()
	res.Body.Close()
	if u := y.settled(id); u.Tokens < 5000 || u.Tokens > 5100 {
		t.Fatalf("a prompt of about 5,000 tokens and 20 or more pieces of an answer were counted as %d", u.Tokens)
	}
}

func TestCloudsAreNeverUsedPastALimit(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var paid atomic.Int32
	y.engine("cloud", []string{"big"}, 0, func(w http.ResponseWriter, r *http.Request) {
		paid.Add(1)
		spends(30, 20, 100, 200*time.Millisecond)(w, r) // 130 each: a cloud charges for its cache too
	})
	y.g.store.SetAlias(Alias{Name: "work", Targets: []string{"m", "big"}})
	big := strings.Replace(ask, `"m"`, `"big"`, 1)
	some, none := 1000, 0

	id := y.limited(Limits{Cloud: &some})
	var u Use
	for range 8 {
		y.together(30, big)
		u = y.settled(id)
	}
	if u.Cloud > 1000 || u.Cloud < 800 || int(paid.Load())*130 != u.Cloud {
		t.Fatalf("a limit of 1,000 cloud tokens ended at %d, after %d requests", u.Cloud, paid.Load())
	}
	res, body := y.post("/v1/chat/completions", big)
	if res.StatusCode != 429 || !strings.Contains(body, "1,000 cloud tokens") || !strings.Contains(body, "It starts again at 00:00") {
		t.Fatal(res.StatusCode, body)
	}

	// Never is never, whatever way a request takes.
	paid.Store(0)
	y.limited(Limits{Cloud: &none})
	for _, name := range []string{"big", "cloud/big", "work"} {
		if res, body = y.post("/v1/chat/completions", strings.Replace(ask, `"m"`, `"`+name+`"`, 1)); res.StatusCode != 403 || !strings.Contains(body, "this key may not use clouds") {
			t.Fatal(name, res.StatusCode, body)
		}
	}
	if now := y.settled(id); now.Refused != u.Refused+4 || now.Requests != u.Requests {
		t.Fatalf("%+v after four more refusals, %+v before", now, u)
	}
	// With one of your own beside it, the cloud is left out, even when that one fails.
	var broken atomic.Bool
	y.engine("box", []string{"m"}, 4, func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			w.WriteHeader(500)
			return
		}
		spends(10, 0, 5, 0)(w, r)
	})
	work := strings.Replace(ask, `"m"`, `"work"`, 1)
	if res, body = y.post("/v1/chat/completions", work); res.StatusCode != 200 || res.Header.Get("X-Inferyard-Machine") != "box" {
		t.Fatal(res.StatusCode, body)
	}
	broken.Store(true)
	if res, body = y.post("/v1/chat/completions", work); res.StatusCode != 500 {
		t.Fatal(res.StatusCode, body)
	}
	last := y.g.ledger.latest(1, func(Record) bool { return true })[0]
	if paid.Load() != 0 || len(last.Path) == 0 || !strings.Contains(last.Path[0].What, "was left out. Its key may not use clouds.") {
		t.Fatalf("the cloud had %d requests; %+v", paid.Load(), last)
	}
}

func TestAKeyForSomeModels(t *testing.T) {
	y := newYard(t)
	y.engine("box", []string{"m", "other", "claude-small"}, 4, spends(10, 0, 5, 0))
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"other"}})
	y.post("/v1/chat/completions", ask) // another key's request, as far as the next one can tell
	y.g.ledger.mu.Lock()
	y.g.ledger.all[0].Key = "another"
	y.g.ledger.mu.Unlock()

	if res, body := y.send("GET", "/api/fleet", ""); res.StatusCode != 200 {
		t.Fatal(body)
	}
	y.limited(Limits{Models: []string{"M", "coding", "claude-*", "auto"}})
	for name, want := range map[string]int{"m": 200, "box/m": 200, "coding": 200, "claude-small": 200, "auto": 200, "auto:code": 200, "other": 403, "box/other": 403, "nothing": 403, "elsewhere/m": 403} {
		res, body := y.post("/v1/chat/completions", strings.Replace(ask, `"m"`, `"`+name+`"`, 1))
		if res.StatusCode != want || (want == 403 && !strings.Contains(body, "It may ask for M, coding, claude-*, auto.")) {
			t.Errorf("%s: %d %s", name, res.StatusCode, body)
		}
	}
	_, body := y.send("GET", "/v1/models", "")
	var list struct{ Data []struct{ ID string } }
	json.Unmarshal([]byte(body), &list)
	var ids []string
	for _, m := range list.Data {
		ids = append(ids, m.ID)
	}
	if strings.Join(ids, " ") != "auto coding claude-small m" && strings.Join(ids, " ") != "auto coding m claude-small" {
		t.Error("it is shown", ids)
	}

	// It was made for someone who needn't see the rest.
	for _, path := range []string{"/api/fleet", "/api/events"} {
		if res, _ := y.send("GET", path, ""); res.StatusCode != 403 {
			t.Error(path, res.StatusCode)
		}
	}
	_, body = y.send("GET", "/api/usage", "")
	var use struct {
		Latest []Record
		Key    KeyView
	}
	json.Unmarshal([]byte(body), &use)
	if len(use.Latest) != 7 || use.Key.Use.Requests != 7 || use.Key.Hash != "" || len(use.Key.Models) != 4 {
		t.Errorf("%d requests, %+v", len(use.Latest), use.Key)
	}
	for _, r := range use.Latest {
		if r.Key == "another" {
			t.Error("it can see what others asked for")
		}
	}
}

func TestAKeyEnds(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.engine("box", []string{"m"}, 4, spends(10, 0, 5, 0))
	id := y.limited(Limits{Until: time.Now().Add(400 * time.Millisecond)})
	if res, body := y.post("/v1/chat/completions", ask); res.StatusCode != 200 {
		t.Fatal(body)
	}
	time.Sleep(450 * time.Millisecond)
	for _, path := range []string{"/v1/chat/completions", "/v1/messages/count_tokens"} {
		if res, body := y.post(path, ask); res.StatusCode != 401 || !strings.Contains(body, "This key stopped working on ") {
			t.Fatal(path, res.StatusCode, body)
		}
	}
	for _, path := range []string{"/v1/models", "/api/fleet", "/api/events", "/api/usage"} {
		if res, body := y.send("GET", path, ""); res.StatusCode != 401 {
			t.Fatal(path, res.StatusCode, body)
		}
	}
	// It can be given more time, by the admin alone.
	more := `{"name":"tests","until":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `"}`
	if res, _ := y.send("PUT", "/api/keys/"+id, more); res.StatusCode != 401 {
		t.Fatal("a key changed its own limits")
	}
	if res, body := y.send("PUT", "/api/keys/"+id, more, "Authorization", "Bearer "+y.own.Admin); res.StatusCode != 204 {
		t.Fatal(body)
	}
	if res, body := y.post("/v1/chat/completions", ask); res.StatusCode != 200 {
		t.Fatal(body)
	}
}

func TestLimitsFromOutside(t *testing.T) {
	y := newYard(t)
	as := []string{"Authorization", "Bearer " + y.own.Admin}
	for _, bad := range []string{`{"name":"x","tokens":-2}`, `{"name":"x","cloud":-2}`, `{"name":"x","atOnce":"3"}`, `{"name":"","tokens":1}`, `nonsense`} {
		if res, body := y.send("POST", "/api/keys", bad, as...); res.StatusCode != 400 || body == "" {
			t.Error(bad, res.StatusCode, body)
		}
	}
	res, body := y.send("POST", "/api/keys", `{"name":"guest","models":[" m ","m",""],"atOnce":2,"tokens":5000,"cloud":0}`, as...)
	if res.StatusCode != 200 {
		t.Fatal(body)
	}
	_, body = y.send("GET", "/api/keys", "", as...)
	var keys []KeyView
	json.Unmarshal([]byte(body), &keys)
	if k := keys[1]; len(keys) != 2 || strings.Join(k.Models, ",") != "m" || k.AtOnce != 2 || k.Tokens != 5000 || k.Cloud == nil || *k.Cloud != 0 || k.Hash != "" || !k.Ends.After(time.Now()) {
		t.Fatalf("%s", body)
	}
	if strings.Contains(body, `"hash"`) {
		t.Error("a key's hash left the gateway")
	}
}

// A test server that never says what it used costs what can be guessed.
func TestAServerThatDoesNotCount(t *testing.T) {
	y := newYard(t)
	y.engine("box", []string{"m"}, 4, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"`+strings.Repeat("word ", 400)+`"},"finish_reason":"stop"}]}`)
	})
	id := y.limited(Limits{Tokens: 1_000_000})
	y.post("/v1/chat/completions", ask)
	if u := y.settled(id); u.Tokens < 450 || u.Tokens > 650 {
		t.Fatalf("an answer of about 500 tokens was counted as %d", u.Tokens)
	}
}

package gateway

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
	"github.com/hfeixas/inferyard/internal/detect"
)

// hears is a web address that keeps what it is told.
type hears struct {
	*httptest.Server
	mu   sync.Mutex
	got  []string
	fail int // how many times to refuse first
}

func newHears(t *testing.T) *hears {
	h := &hears{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" { // an agent that runs on this machine, asking what this is
			return
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.fail > 0 {
			h.fail--
			http.Error(w, "not now", 503)
			return
		}
		var in struct {
			Text    string
			Changes []Change
		}
		if json.Unmarshal([]byte(body(r)), &in) != nil || len(in.Changes) == 0 {
			http.Error(w, "what?", 400)
			return
		}
		h.got = append(h.got, in.Text)
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *hears) all() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string{}, h.got...)
}

// runs says which models a machine runs, as its agent would.
func (y *yard) runs(machine string, models ...string) {
	y.t.Helper()
	if !y.g.store.joined(machine) {
		if err := y.g.store.Join(machine, strings.Repeat("secret of "+machine, 5)); err != nil {
			y.t.Fatal(err)
		}
	}
	s := detect.Server{Port: 8000, Engine: "vllm", State: detect.Ready, APIs: []string{"chat"}}
	for _, m := range models {
		s.Models = append(s.Models, detect.Model{ID: m, Loaded: true, Kind: "chat"})
	}
	r := agent.Report{ID: machine, Name: machine}
	if len(models) > 0 {
		r.Servers = []detect.Server{s}
	}
	y.g.fleet.report(r)
}

func TestToldOnceForEachChangeAndNotForABlink(t *testing.T) {
	t.Parallel()
	// Not served, so that only this test's clock says when to look.
	g, _, err := New(t.TempDir(), "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	go g.deliver(t.Context())
	y, to, at := &yard{t: t, g: g}, newHears(t), time.Now()
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"big", "small"}})
	y.runs("mac", "big")
	y.runs("spark", "small", "other")
	g.store.SetTell(Tell{URL: to.URL, Models: true})
	pass := func(d time.Duration) { // looks every few seconds, as it would
		for end := at.Add(d); at.Before(end); at = at.Add(lookAgain) {
			y.g.lookAt(at)
		}
	}
	expect := func(when string, want ...string) {
		t.Helper()
		for range 100 {
			if len(to.all()) >= len(want) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(30 * time.Millisecond) // one too many would be here by now
		if got := to.all(); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("%s:\n got %q\nwant %q", when, got, want)
		}
		to.mu.Lock()
		to.got = nil
		to.mu.Unlock()
	}
	pass(2 * time.Minute)
	expect("all is well")

	y.runs("mac")
	pass(steadyFor - lookAgain)
	y.runs("mac", "big")
	pass(2 * time.Minute)
	expect("a restart")

	y.runs("mac")
	pass(10 * time.Minute)
	expect("the first choice stops", "big on mac has stopped.\ncoding is on its fallback, small on spark. big isn't running.")

	y.runs("spark", "other")
	pass(10 * time.Minute)
	expect("the fallback stops", "small on spark has stopped.\ncoding can't answer. big isn't running.")

	y.runs("mac", "big")
	pass(10 * time.Minute)
	expect("the first is back", "big on mac is back.\ncoding is back. big on mac answers.")

	// Taken away on purpose: nobody needs telling of the model, but the name that lost it is worth a word.
	y.g.store.Share(place("mac", 8000), false)
	pass(10 * time.Minute)
	expect("taken away", "coding can't answer. big runs on mac, but Inferyard isn't using it.")
	y.g.store.DropAlias("coding")
	y.g.store.DropMachine("spark")
	y.g.fleet.forget("spark")
	pass(10 * time.Minute)
	expect("removed")
}

func TestARestartedGatewayDoesNotRepeatItself(t *testing.T) {
	t.Parallel()
	dir, at := t.TempDir(), time.Now()
	down := map[string]thing{"name a": {Kind: "name", Name: "a", state: nameDown, text: "a can't answer."}}
	w := newWatcher(dir)
	if said := w.look(at, down); len(said) != 0 {
		t.Fatalf("told at once: %v", said)
	}
	if said := w.look(at.Add(steadyFor), down); len(said) != 1 || said[0].State != nameDown || !said[0].Since.Equal(at.UTC().Truncate(time.Second)) {
		t.Fatalf("told %+v", said)
	}
	w = newWatcher(dir)
	w.look(at.Add(time.Hour), down)
	if said := w.look(at.Add(2*time.Hour), down); len(said) != 0 {
		t.Fatalf("told again: %v", said)
	}
	// Someone new is told what changes from here, not what is so already.
	w.renew()
	w.look(at.Add(3*time.Hour), down)
	if said := w.look(at.Add(4*time.Hour), down); len(said) != 0 {
		t.Fatalf("a new address was told of old news: %v", said)
	}
	os.WriteFile(w.path, []byte("null"), 0o600)
	newWatcher(dir).look(at, down) // a damaged file is no reason to stop
}

func TestAMessageIsTriedAgainAndKeepsItsSecret(t *testing.T) {
	t.Parallel()
	y, to := newYard(t), newHears(t)
	to.fail = 1
	y.g.store.SetTell(Tell{URL: to.URL + "/secret"})
	y.g.watcher.post <- []Change{{Text: "first"}}
	y.g.watcher.post <- []Change{{Text: "second"}}
	within(t, 10*time.Second, "both arrive", func() bool { return len(to.all()) == 2 })
	if got := to.all(); got[0] != "first" || got[1] != "second" {
		t.Errorf("out of order: %q", got)
	}
	if res, said := y.send("POST", "/api/tell", "", y.admin()...); res.StatusCode != 200 || !strings.HasPrefix(to.all()[2], "Inferyard can reach you here.") {
		t.Errorf("the test message: %d %s", res.StatusCode, said)
	}
	to.Close()
	res, said := y.send("POST", "/api/tell", "", y.admin()...)
	if res.StatusCode != 502 || strings.Contains(said, "secret") {
		t.Errorf("%d %s", res.StatusCode, said)
	}
	for _, wrong := range []string{"file:///etc/passwd", "hello", "https://"} {
		if res, _ := y.send("PUT", "/api/tell", `{"url":"`+wrong+`"}`, y.admin()...); res.StatusCode != 400 {
			t.Errorf("%s was accepted", wrong)
		}
	}
	if res, _ := y.send("GET", "/api/tell", ""); res.StatusCode == 200 {
		t.Error("a tool's key can read the address")
	}
}

func TestLetters(t *testing.T) {
	said := []Change{{Kind: "name", Name: "a", State: nameDown, Text: "a <!channel> @everyone can't answer."}, {Text: "b is back."}}
	for host, want := range map[string]string{
		"hooks.slack.com":       `{"text":"a \u0026lt;!channel\u0026gt; @everyone can't answer.\nb is back."}`,
		"discord.com":           `{"allowed_mentions":{"parse":[]},"content":"a \u003c!channel\u003e @everyone can't answer.\nb is back."}`,
		"chat.googleapis.com":   `{"text":"a \u003c!channel\u003e @everyone can't answer.\nb is back."}`,
		"ntfy.sh":               "a <!channel> @everyone can't answer.\nb is back.",
		"notslack.com":          `"changes":[{"kind":"name","name":"a","state":"down"`,
		"slack.com.example.org": `"changes":[`,
	} {
		if got, _ := letter(host, said); !strings.Contains(string(got), want) || (host[0] != 'n' && !strings.HasPrefix(host, "slack.com.") && string(got) != want) {
			t.Errorf("%s got %s", host, got)
		}
	}
	if got, _ := letter("discord.com", []Change{{Text: strings.Repeat("é", 5000)}}); len([]rune(string(got))) > 2000 {
		t.Error("too long for Discord")
	}
}

// reading is a page of metrics, taken apart by the rules of Prometheus's text format.
func reading(t *testing.T, text string) map[string]float64 {
	t.Helper()
	line := regexp.MustCompile(`^([a-z_]+)\{((?:[a-z]+="(?:[^"\\\n]|\\["\\n])*",?)*)\} (\S+)$`)
	out, kinds, family := map[string]float64{}, map[string]string{}, ""
	if !strings.HasSuffix(text, "\n") {
		t.Error("the last line has no end")
	}
	for l := range strings.Lines(text) {
		l = strings.TrimSuffix(l, "\n")
		if f := strings.Fields(l); strings.HasPrefix(l, "# HELP ") {
			continue
		} else if strings.HasPrefix(l, "# TYPE ") {
			if family = f[2]; kinds[family] != "" {
				t.Errorf("%s is there twice", family)
			}
			kinds[family] = f[3]
			continue
		}
		m := line.FindStringSubmatch(l)
		if m == nil {
			t.Errorf("not a line Prometheus reads: %s", l)
			continue
		}
		v, err := strconv.ParseFloat(m[3], 64)
		name := m[1]
		if kinds[family] == "histogram" {
			for _, end := range []string{"_bucket", "_sum", "_count"} {
				name = strings.TrimSuffix(name, end)
			}
		}
		if err != nil || name != family || (kinds[family] == "counter" && !strings.HasSuffix(name, "_total")) {
			t.Errorf("out of place under %s %s: %s", kinds[family], family, l)
		}
		if _, twice := out[m[1]+"{"+m[2]+"}"]; twice {
			t.Errorf("twice: %s", l)
		}
		out[m[1]+"{"+m[2]+"}"] = v
	}
	return out
}

func TestMetrics(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.engine("mac", []string{"m", `odd"\name`}, 2, spends(100, 60, 5, 20*time.Millisecond))
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"gone", "m"}})
	for range 3 {
		y.post("/v1/chat/completions", strings.Replace(ask, `"m"`, `"coding"`, 1))
	}
	y.post("/v1/chat/completions", strings.Replace(ask, `"m"`, `"made up"`, 1))
	id := y.limited(Limits{AtOnce: 1})
	y.settled(id)
	y.limited(Limits{PerMinute: 1})
	for range 5 {
		y.post("/v1/chat/completions", ask)
	}
	if res, _ := y.send("GET", "/metrics", ""); res.StatusCode != 403 {
		t.Errorf("a key with limits read everyone's figures: %d", res.StatusCode)
	}
	y.limited(Limits{})
	y.g.store.SetLimits(everything, Rule{Limits: Limits{Tokens: 5000}})
	y.g.store.SetLimits(machineScope("mac"), Rule{Name: "mac", Limits: Limits{Tokens: 4000}})
	res, text := y.send("GET", "/metrics", "")
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	got := reading(t, text)
	if n := got[`inferyard_limit_used{of="everything",name="Everything together",limit="tokens_a_day"}`]; n != 135 {
		t.Errorf("%v tokens of the day's limit are used, not 135", n)
	}
	for k, want := range map[string]float64{
		`inferyard_limit{of="everything",name="Everything together",limit="tokens_a_day"}`:  5000,
		`inferyard_limit{of="machine",name="mac",limit="tokens_a_day"}`:                     4000,
		`inferyard_info{version="test"}`:                                                    1,
		`inferyard_machine_up{machine="mac"}`:                                               1,
		`inferyard_name_up{name="coding"}`:                                                  1,
		`inferyard_name_on_fallback{name="coding"}`:                                         1,
		`inferyard_name_running{name="coding"}`:                                             0,
		`inferyard_requests_total{tool="tests",model="m",machine="mac",outcome="answered"}`: 3,
		`inferyard_requests_total{tool="tests",model="",machine="",outcome="failed"}`:       1,
		`inferyard_requests_total{tool="tests",model="",machine="",outcome="limited"}`:      5,
		`inferyard_tokens_total{tool="tests",model="m",machine="mac",kind="cached"}`:        180,
		`inferyard_tokens_total{tool="tests",model="m",machine="mac",kind="read"}`:          120,
		`inferyard_tokens_total{tool="tests",model="m",machine="mac",kind="written"}`:       15,
		`inferyard_request_seconds_count{model="m",machine="mac"}`:                          3,
		`inferyard_request_seconds_bucket{model="m",machine="mac",le="+Inf"}`:               3,
	} {
		if v, there := got[k]; !there || v != want {
			t.Errorf("%s is %v (there: %v), not %v", k, v, there, want)
		}
	}
	if strings.Contains(text, "made up") {
		t.Error("a name that a client made up became a series")
	}
	if !strings.Contains(text, `model="odd\"\\name"`) {
		t.Error("the odd name isn't there as it should be written")
	}
	for i := range 60 { // guessing keys here is no quicker than anywhere else
		res, _ = y.send("GET", "/metrics", "", "Authorization", fmt.Sprint("Bearer wrong", i))
	}
	if res.StatusCode != 429 {
		t.Errorf("60 wrong keys, and the answer is still %d", res.StatusCode)
	}
}

func TestHistogram(t *testing.T) {
	h := &histogram{bounds: []float64{1, 5}, in: make([]int, 3)}
	for _, v := range []float64{0.5, 1, 1.1, 5, 5.1, 100} {
		h.add(v)
	}
	var b strings.Builder
	h.write(&b, "x", `a="b"`)
	if want := "x_bucket{a=\"b\",le=\"1\"} 2\nx_bucket{a=\"b\",le=\"5\"} 4\nx_bucket{a=\"b\",le=\"+Inf\"} 6\nx_sum{a=\"b\"} 112.7\nx_count{a=\"b\"} 6\n"; b.String() != want {
		t.Errorf("got\n%s", b.String())
	}
}

// The file's sums are the page's.
func TestUsageAsAFile(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.engine("mac", []string{"m"}, 4, spends(100, 60, 5, 0))
	y.engine("spark", []string{"n"}, 4, spends(7, 0, 3, 0))
	for i := range 12 {
		y.post("/v1/chat/completions", model([]string{"m", "n", "=HYPERLINK(1)"}[i%3]), "X-Inferyard-Task", "a, \"b\"")
	}
	id := y.g.store.Keys()[0].ID
	y.settled(id)
	y.g.ledger.add(Record{At: time.Now().Add(-30 * time.Hour), Client: "old", Key: "other", Model: "m", In: 1000, Status: 200})
	sums := func(path string, key ...string) (n, failed, in, cached, out int) {
		res, text := y.send("GET", path, "", key...)
		if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Disposition"), ".csv") {
			t.Fatalf("%s: %d %v", path, res.StatusCode, res.Header)
		}
		rows, err := csv.NewReader(strings.NewReader(text)).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		at := map[string]int{}
		for i, c := range rows[0] {
			at[c] = i
		}
		for _, r := range rows[1:] {
			num := func(c string) int { v, _ := strconv.Atoi(r[at[c]]); return v }
			if n++; num("status") != 200 {
				failed++
				if r[at["asked for"]] != "'=HYPERLINK(1)" {
					t.Errorf("a spreadsheet would run %q", r[at["asked for"]])
				}
			}
			in, cached, out = in+num("tokens read"), cached+num("of them cached"), out+num("tokens written")
		}
		return
	}
	for _, hours := range []string{"24", "168"} {
		n, failed, in, cached, out := sums("/api/usage.csv?hours="+hours, y.admin()...)
		_, text := y.send("GET", "/api/usage?hours="+hours, "", y.admin()...)
		var page struct{ Clients []Total }
		json.Unmarshal([]byte(text), &page)
		var all Total
		for _, c := range page.Clients {
			all.Requests, all.Failed, all.In, all.Cached, all.Out = all.Requests+c.Requests, all.Failed+c.Failed, all.In+c.In, all.Cached+c.Cached, all.Out+c.Out
		}
		if n != all.Requests || failed != all.Failed || in != all.In || cached != all.Cached || out != all.Out || n < 12 {
			t.Errorf("%s hours: the file says %d %d %d %d %d, the page %+v", hours, n, failed, in, cached, out, all)
		}
	}
	y.limited(Limits{Tokens: 1e6})
	if n, _, in, _, _ := sums("/api/usage.csv?hours=168"); n != 12 || in != 428 {
		t.Errorf("a key with limits sees %d requests and %d tokens, not only its own", n, in)
	}
	if u, _ := url.Parse(y.url); u != nil {
		res, _ := http.Get(y.url + "/api/usage.csv")
		if res.StatusCode != 401 {
			t.Errorf("without a key: %d", res.StatusCode)
		}
	}
}

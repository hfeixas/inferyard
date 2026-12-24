package gateway

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What Prometheus reads. Counters begin at nothing when the gateway starts, as it expects. A name that a client made up
// is never a label, or anyone could make as many series as they like.

// firsts and whole are the bounds, in seconds, of how long an answer took to begin and to end.
var (
	firsts = []float64{0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}
	whole  = []float64{0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600, 1800}
)

type histogram struct {
	bounds []float64
	in     []int // one more than bounds: the last is for what is above them all
	sum    float64
	n      int
}

func (h *histogram) add(v float64) {
	i, _ := slices.BinarySearch(h.bounds, v)
	h.in[i]++
	h.sum, h.n = h.sum+v, h.n+1
}

// tallies count what the ledger is given, by its labels as they will be written.
type tallies struct {
	mu            sync.Mutex
	requests      map[string]int
	tokens, again map[string]int
	cost          map[string]Money
	first, length map[string]*histogram
}

func newTallies() *tallies {
	return &tallies{requests: map[string]int{}, tokens: map[string]int{}, again: map[string]int{}, cost: map[string]Money{}, first: map[string]*histogram{}, length: map[string]*histogram{}}
}

func (t *tallies) add(r Record) {
	t.mu.Lock()
	defer t.mu.Unlock()
	how := "answered"
	switch {
	case r.Status == 499:
		how = "left"
	case r.Limit != "":
		how = "limited"
	case r.failed():
		how = "failed"
	}
	t.requests[labels("tool", r.Client, "model", r.Model, "machine", r.Machine, "outcome", how)]++
	for _, k := range []struct {
		kind string
		n    int
	}{{"read", r.In - r.Cached}, {"cached", r.Cached}, {"written", r.Out}} {
		if k.n > 0 {
			t.tokens[labels("tool", r.Client, "model", r.Model, "machine", r.Machine, "kind", k.kind)] += k.n
		}
	}
	if r.Again != nil {
		t.again[labels("tool", r.Client, "model", r.Model, "machine", r.Machine, "why", r.Again.Why)] += r.Again.Tokens
	}
	if r.Cost > 0 {
		t.cost[labels("tool", r.Client, "model", r.Model, "machine", r.Machine)] += r.Cost
	}
	if how != "answered" {
		return
	}
	at := labels("model", r.Model, "machine", r.Machine)
	note := func(to map[string]*histogram, bounds []float64, ms int) {
		if to[at] == nil {
			to[at] = &histogram{bounds: bounds, in: make([]int, len(bounds)+1)}
		}
		to[at].add(float64(ms) / 1000)
	}
	if note(t.length, whole, r.Ms); r.FirstMs > 0 {
		note(t.first, firsts, r.FirstMs)
	}
}

var escapes = strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`)

// labels writes pairs of names and values as Prometheus reads them.
func labels(pairs ...string) string {
	var b strings.Builder
	for i := 0; i < len(pairs); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(pairs[i] + `="` + escapes.Replace(strings.ToValidUTF8(pairs[i+1], "?")) + `"`)
	}
	return b.String()
}

func bit01(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func (g *Gateway) metrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	family := func(name, kind, help string) { fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind) }
	// lines come sorted, so that two readings can be compared.
	lines := func(name, kind, help string, all map[string]string) {
		if len(all) == 0 {
			return
		}
		family(name, kind, help)
		for _, l := range slices.Sorted(maps.Keys(all)) {
			fmt.Fprintf(w, "%s{%s} %s\n", name, l, all[l])
		}
	}
	lines("inferyard_info", "gauge", "The gateway's version.", map[string]string{labels("version", g.version): "1"})

	machines, up, slots, busy, waiting := map[string]string{}, map[string]string{}, map[string]string{}, map[string]string{}, map[string]string{}
	for _, m := range g.fleet.view() {
		if m.Account {
			continue // a cloud has no agent
		}
		machines[labels("machine", m.Name)] = bit01(m.Online)
		for _, s := range m.Servers {
			if !s.Shared {
				continue
			}
			at := labels("machine", m.Name, "port", strconv.Itoa(s.Port), "engine", s.Name)
			ready := m.Online && (s.State == "ready" || s.State == "busy")
			if s.Load != nil && ready {
				slots[at], busy[at], waiting[at] = strconv.Itoa(s.Load.Slots), strconv.Itoa(max(s.Load.Running, 0)), strconv.Itoa(max(s.Load.Waiting, 0))
			}
			if s.Cloud {
				continue // it may list hundreds
			}
			for _, x := range s.Models {
				up[labels("model", x.ID, "machine", m.Name, "port", strconv.Itoa(s.Port))] = bit01(ready && x.Resting == "")
			}
		}
	}
	lines("inferyard_machine_up", "gauge", "Whether a machine's agent is connected.", machines)
	lines("inferyard_model_up", "gauge", "Whether a model that is offered can answer. Models at clouds are not listed.", up)
	lines("inferyard_server_slots", "gauge", "How many requests a server runs at once.", slots)
	lines("inferyard_server_running", "gauge", "Requests a server is running, the gateway's and others'.", busy)
	lines("inferyard_server_waiting", "gauge", "Requests that wait at a server.", waiting)

	names, back, now := map[string]string{}, map[string]string{}, map[string]string{}
	all := g.fleet.backends()
	for _, a := range g.store.Aliases() {
		v, l, n := g.doing(a, all), labels("name", a.Name), 0
		for _, at := range g.paths.of(a.Name) {
			n += at
		}
		names[l], back[l], now[l] = bit01(v.State != nameDown && v.State != nameSpent), bit01(v.State == nameFallback), strconv.Itoa(n)
	}
	lines("inferyard_name_up", "gauge", "Whether anything answers to a name.", names)
	lines("inferyard_name_on_fallback", "gauge", "Whether a name's first choice can't answer and another does.", back)
	lines("inferyard_name_running", "gauge", "Requests to a name that are running now.", now)

	used, most := map[string]string{}, map[string]string{}
	for _, q := range g.quotas(g.gate.now()) {
		of, _, _ := strings.Cut(q.scope, " ")
		l := labels("of", map[string]string{everything: "everything", "key": "tool", "machine": "machine", "model": "model"}[of], "name", q.name, "limit", map[string]string{"tokens": "tokens_a_day", "cloud": "cloud_tokens_a_day", "money": "dollars_a_day", "month": "dollars_a_month"}[q.kind])
		used[l], most[l] = strconv.FormatInt(q.used, 10), strconv.FormatInt(q.most, 10)
		if q.dollars() {
			used[l], most[l] = Money(q.used).dollars(), Money(q.most).dollars()
		}
	}
	lines("inferyard_limit", "gauge", "The limits for a day or a month that are set.", most)
	lines("inferyard_limit_used", "gauge", "What has been used of each of them since the day or month began.", used)

	t := g.ledger.tallies
	t.mu.Lock()
	defer t.mu.Unlock()
	counters := func(name, help string, all map[string]int) {
		text := map[string]string{}
		for l, n := range all {
			text[l] = strconv.Itoa(n)
		}
		lines(name, "counter", help, text)
	}
	counters("inferyard_requests_total", "Requests since the gateway started, by how they ended.", t.requests)
	counters("inferyard_tokens_total", "Tokens read, taken from a cache and written.", t.tokens)
	if len(t.again) > 0 {
		counters("inferyard_read_again_tokens_total", "Tokens read once more though a server had them in its cache, by why.", t.again)
	}
	spent := map[string]string{}
	for l, m := range t.cost {
		spent[l] = m.dollars()
	}
	lines("inferyard_cost_dollars_total", "counter", "What clouds ask for the requests, where the price is known.", spent)
	for _, h := range []struct {
		name, help string
		all        map[string]*histogram
	}{{"inferyard_first_token_seconds", "How long a streamed answer took to begin.", t.first}, {"inferyard_request_seconds", "How long an answer took in all.", t.length}} {
		if len(h.all) == 0 {
			continue
		}
		family(h.name, "histogram", h.help)
		for _, l := range slices.Sorted(maps.Keys(h.all)) {
			h.all[l].write(w, h.name, l)
		}
	}
}

func (h *histogram) write(w io.Writer, name, labels string) {
	n := 0
	for i, b := range h.bounds {
		n += h.in[i]
		fmt.Fprintf(w, "%s_bucket{%s,le=\"%g\"} %d\n", name, labels, b, n)
	}
	fmt.Fprintf(w, "%s_bucket{%s,le=\"+Inf\"} %d\n%s_sum{%s} %g\n%s_count{%s} %d\n", name, labels, h.n, name, labels, h.sum, name, labels, h.n)
}

// Usage as a file --------------------------------------------------------------------------------------------------------

var columns = []string{"at", "tool", "asked for", "model", "machine", "status", "tokens read", "of them cached", "tokens written", "tokens at clouds", "cost in dollars", "first token ms", "total ms", "for", "chosen by auto because", "run", "task", "agent", "error", "effort requested", "effort sent", "effort change"}

func (r *Record) row() []string {
	n, cost := strconv.Itoa, r.Cost.dollars()
	if r.unpriced() > 0 {
		cost = "not known"
	}
	return []string{r.At.UTC().Format("2006-01-02T15:04:05.000Z"), r.Client, r.Asked, r.Model, r.Machine, n(r.Status), n(r.In), n(r.Cached), n(r.Out), n(r.Cloud), cost, n(r.FirstMs), n(r.Ms), cmp.Or(r.Job, "chat"), r.Why, r.Run, r.Task, r.Agent, r.Error, r.EffortRequested, r.EffortSent, r.EffortNote}
}

// usageFile is every request of a period, for a spreadsheet. A key with limits gets only its own.
func (g *Gateway) usageFile(w http.ResponseWriter, r *http.Request) {
	only, ok := g.counts(w, r, map[string]any{})
	if !ok {
		return
	}
	hours := number(r.URL.Query(), "hours", 1, 24)
	since := time.Now().Add(-time.Duration(hours) * time.Hour)
	all := g.ledger.latest(2*kept, func(x Record) bool { return x.At.After(since) && (only == "" || x.Key == only) })
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="inferyard-usage-`+time.Now().Format("2006-01-02")+`.csv"`)
	out := csv.NewWriter(w)
	out.Write(columns)
	for i := len(all) - 1; i >= 0; i-- { // the first request first
		row := all[i].row()
		for j := range row {
			row[j] = cell(row[j])
		}
		out.Write(row)
	}
	out.Flush()
}

// cell keeps a spreadsheet from taking text for a formula: a client chooses the names it asks for.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

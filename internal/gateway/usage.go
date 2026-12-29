package gateway

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"
)

// Record is one request, without a word of what was said in it.
type Record struct {
	At      time.Time `json:"at"`
	Client  string    `json:"client"`
	Key     string    `json:"key,omitempty"` // the client's key, by its id
	Asked   string    `json:"asked"`         // the name the client used
	Model   string    `json:"model"`
	Machine string    `json:"machine"`
	Place   string    `json:"place"`
	Run     string    `json:"run,omitempty"`
	Task    string    `json:"task,omitempty"`
	Agent   string    `json:"agent,omitempty"`
	Talk    string    `json:"talk,omitempty"` // the conversation it is part of
	In      int       `json:"in"`
	Cached  int       `json:"cached"`
	Out     int       `json:"out"`
	FirstMs int       `json:"firstMs"`
	Ms      int       `json:"ms"`
	Status  int       `json:"status"`
	Tries   int       `json:"tries,omitempty"`  // servers tried before this one
	Before  int       `json:"before,omitempty"` // of ms and firstMs, spent before this server was asked
	Queued  bool      `json:"queued,omitempty"`
	Tools   bool      `json:"tools,omitempty"` // the model used a tool
	Why     string    `json:"why,omitempty"`   // what auto took the request for
	Job     string    `json:"job,omitempty"`   // what it was for, when that isn't chat
	Error   string    `json:"error,omitempty"`
	Limit   string    `json:"limit,omitempty"`  // the limit that turned it away
	By      string    `json:"by,omitempty"`     // whose limit that was, by its scope
	About   int       `json:"about,omitempty"`  // tokens it must have used that no server counted, as when the client left early
	Cloud   int       `json:"cloud,omitempty"`  // of all its tokens, those at a cloud
	Cost    Money     `json:"cost,omitempty"`   // what a cloud asks for it, in dollars
	Priced  bool      `json:"priced,omitempty"` // whether that is known: a free model costs nothing
	// EffortSent is the setting on the final upstream request, not a measurement of how much the model thought.
	EffortRequested string `json:"effortRequested,omitempty"`
	EffortSent      string `json:"effortSent,omitempty"`
	EffortNote      string `json:"effortNote,omitempty"`
	ReasoningTokens int    `json:"reasoningTokens,omitempty"` // only what the server reported
	Reasoning       bool   `json:"reasoning,omitempty"`       // observed, not inferred from a setting
	ToolCalls       int    `json:"toolCalls,omitempty"`
	MCPCalls        int    `json:"mcpCalls,omitempty"` // of ToolCalls
	// Path explains the choices. Hops are the attempts, in the order they started, including ones made in parallel.
	TraceID string `json:"traceId,omitempty"`
	Route   string `json:"route,omitempty"`   // as resolved at the time, before a name could be changed
	Context int    `json:"context,omitempty"` // the final model's capacity
	Path    []Step `json:"path,omitempty"`
	Hops    []Hop  `json:"hops,omitempty"`
	// Without are settings it came with that the model doesn't take, by their names.
	Without []string `json:"without,omitempty"`
	// Trial says that a model on trial for the name was asked: trialNew when it answered, trialLost when another had to.
	Trial string `json:"trial,omitempty"`
	// Again is what it read once more though a server had it in its cache.
	Again *Again `json:"again,omitempty"`
}

// failed says that it got no answer, or half of one. A client that left has changed its mind; nothing failed.
func (r *Record) failed() bool { return r.Status != 499 && (r.Status != 200 || r.Error != "") }

// unpriced is 1 for a request that cost something nobody knows.
func (r *Record) unpriced() int {
	if r.Cloud > 0 && !r.Priced {
		return 1
	}
	return 0
}

// waited is how long it took to begin an answer, or to fail to.
func (r *Record) waited() int { return cmp.Or(int(r.FirstMs), int(r.Ms)) }

// Step is one thing that happened on a request's way to its answer.
type Step struct {
	Model   string `json:"model,omitempty"`
	Machine string `json:"machine,omitempty"`
	What    string `json:"what"`
	Ms      int    `json:"ms,omitempty"` // how long that took
	// A skipped deployment never got an attempt. Capture its load at the
	// initial choice, not when the fallback eventually finishes.
	Skipped bool   `json:"skipped,omitempty"`
	Place   string `json:"place,omitempty"`
	Cloud   bool   `json:"cloud,omitempty"`
	Slots   int    `json:"slots,omitempty"`
	Busy    int    `json:"busy,omitempty"`
}

// Hop is one attempt, including any wait for a place there. Both offsets are from Record.At.
type Hop struct {
	Machine string `json:"machine"`
	Place   string `json:"place"`
	Model   string `json:"model"`
	Cloud   bool   `json:"cloud,omitempty"`
	StartMs int    `json:"startMs"`
	EndMs   int    `json:"endMs"`
	Slots   int    `json:"slots"`
	Busy    int    `json:"busy"`
	Status  int    `json:"status,omitempty"` // upstream HTTP status, if any
	What    string `json:"what,omitempty"`   // outcome; empty while under way
}

// A finished attempt can take less than a millisecond. Only open attempts omit the end.
func (h Hop) MarshalJSON() ([]byte, error) {
	type wire Hop
	if h.What != "" {
		return json.Marshal(wire(h))
	}
	return json.Marshal(struct {
		wire
		EndMs *int `json:"endMs,omitempty"`
	}{wire: wire(h)})
}

const kept = 20000

// ledger keeps the latest requests in memory and all of them in a file.
type ledger struct {
	writeMu sync.Mutex // serializes disk appends and handover retirement outside mu
	mu      sync.Mutex
	all     []Record
	used    map[string]bool     // models seen using a tool, by place and name
	good    map[string][]Record // each model's last answers, by place and name
	file    *os.File
	dir     string
	retired bool // another gateway writes the log from now on
	// tallies count what was asked since the gateway started, for Prometheus.
	tallies *tallies
}

func (l *ledger) keep(r Record) {
	l.all = append(l.all, r)
	if len(l.all) > 2*kept {
		l.all = slices.Clone(l.all[len(l.all)-kept:])
	}
	at := r.Place + " " + r.Model
	if r.Tools {
		l.used[at] = true
	}
	if r.Status == 200 && r.Error == "" {
		last := append(l.good[at], r)
		if len(last) > 80 {
			last = slices.Clone(last[40:])
		}
		l.good[at] = last
	}
}

// answered is when a model at a place last finished an answer.
func (l *ledger) answered(at, model string) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	if last := l.good[at+" "+model]; len(last) > 0 {
		r := last[len(last)-1]
		return r.At.Add(time.Duration(r.Ms) * time.Millisecond)
	}
	return time.Time{}
}

func (l *ledger) usesTools(at, model string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.used[at+" "+model]
}

// openLedger reads the log in dir. seen is told of every request in it.
func openLedger(dir string, seen func(Record)) (*ledger, error) {
	path := filepath.Join(dir, "requests.jsonl")
	l := &ledger{dir: dir, used: map[string]bool{}, good: map[string][]Record{}, tallies: newTallies()}
	if f, err := os.Open(path); err == nil {
		lines := bufio.NewScanner(f)
		lines.Buffer(nil, 1<<20)
		for lines.Scan() {
			var r Record
			if json.Unmarshal(lines.Bytes(), &r) == nil {
				l.keep(r)
				seen(r)
			}
		}
		f.Close()
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	l.file = f
	return l, err
}

func (l *ledger) add(r Record) { l.finish(r, nil) }

// finish moves a request from active to history in a single step, even for readers racing its completion.
func (l *ledger) finish(r Record, active *activeRoutes) {
	line, _ := json.Marshal(r)
	l.tallies.add(r)
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	l.mu.Lock()
	if active != nil {
		delete(*active, r.TraceID)
	}
	l.keep(r)
	retired := l.retired
	l.mu.Unlock()
	if retired {
		_ = l.leave(line)
		return
	}
	_, _ = l.file.Write(append(line, '\n'))
}

func (l *ledger) latest(n int, keep func(Record) bool) []Record {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Record{}
	for i := len(l.all) - 1; i >= 0 && len(out) < n; i-- {
		if keep(l.all[i]) {
			out = append(out, l.all[i])
		}
	}
	return out
}

// longestRun is how long a request may take. They are kept in the order they ended, so one that began before many others can
// come after them.
const longestRun = 24 * time.Hour

// back visits the requests since a moment, the latest first. They aren't to be kept or changed.
func (l *ledger) back(since time.Time, visit func(*Record)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.all) - 1; i >= 0 && l.all[i].At.After(since.Add(-longestRun)); i-- {
		if l.all[i].At.After(since) {
			visit(&l.all[i])
		}
	}
}

// speed is the middle of a model's last requests, each counted only for what it can show.
func (l *ledger) speed(at, model string) Speed {
	var write, read, first []float64
	l.mu.Lock()
	last := slices.Clone(l.good[at+" "+model])
	l.mu.Unlock()
	for _, r := range last[max(0, len(last)-40):] {
		if after := r.Ms - r.FirstMs; r.Out >= 24 && r.FirstMs > 0 && after > 0 {
			write = append(write, float64(r.Out-1)*1000/float64(after))
		}
		if fresh := r.In - r.Cached; fresh >= 1000 && r.FirstMs > 0 && !r.Queued {
			read = append(read, float64(fresh)*1000/float64(max(1, r.FirstMs-r.Before)))
		}
		if r.FirstMs > 0 {
			first = append(first, float64(r.FirstMs-r.Before))
		}
	}
	return Speed{Write: middle(write), Read: middle(read), FirstMs: int(middle(first)), Samples: len(first)}
}

func middle(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	return v[len(v)/2]
}

// Total is what a group of requests used.
type Total struct {
	Name     string  `json:"name"`
	Requests int     `json:"requests"`
	Failed   int     `json:"failed"`
	In       int     `json:"in"`
	Cached   int     `json:"cached"`
	Out      int     `json:"out"`
	Cost     Money   `json:"cost"`
	Unpriced int     `json:"unpriced,omitempty"` // requests whose cost isn't known
	FirstMs  int     `json:"firstMs"`
	Write    float64 `json:"write"`
}

type totalAcc struct {
	Total
	first []float64
	write []float64
}

func (a *totalAcc) add(r *Record) {
	a.Requests++
	a.In, a.Cached, a.Out = a.In+r.In, a.Cached+r.Cached, a.Out+r.Out
	a.Cost, a.Unpriced = a.Cost+r.Cost, a.Unpriced+r.unpriced()
	if r.failed() {
		a.Failed++
	}
	if r.Status == 200 && r.Error == "" && r.FirstMs > 0 {
		a.first = append(a.first, float64(r.FirstMs))
		if r.Out >= 24 && r.Ms > r.FirstMs {
			a.write = append(a.write, float64(r.Out-1)*1000/float64(r.Ms-r.FirstMs))
		}
	}
}

func finishTotals(groups map[string]*totalAcc) []Total {
	out := make([]Total, 0, len(groups))
	for _, a := range groups {
		a.FirstMs, a.Write = int(middle(a.first)), middle(a.write)
		out = append(out, a.Total)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Requests != out[j].Requests {
			return out[i].Requests > out[j].Requests
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func totals(all []Record, by func(Record) string) []Total {
	groups := map[string]*totalAcc{}
	for i := range all {
		if name := by(all[i]); name != "" {
			a := groups[name]
			if a == nil {
				a = &totalAcc{Total: Total{Name: name}}
				groups[name] = a
			}
			a.add(&all[i])
		}
	}
	return finishTotals(groups)
}

func usageBreakdowns(all []Record) (cost Money, unpriced int, models, clients, runs, tasks, agents []Total) {
	mMap := map[string]*totalAcc{}
	cMap := map[string]*totalAcc{}
	rMap := map[string]*totalAcc{}
	tMap := map[string]*totalAcc{}
	aMap := map[string]*totalAcc{}
	put := func(m map[string]*totalAcc, name string, r *Record) {
		if name == "" {
			return
		}
		acc := m[name]
		if acc == nil {
			acc = &totalAcc{Total: Total{Name: name}}
			m[name] = acc
		}
		acc.add(r)
	}
	for i := range all {
		r := &all[i]
		cost += r.Cost
		unpriced += r.unpriced()
		put(mMap, r.Model, r)
		put(cMap, r.Client, r)
		put(rMap, r.Run, r)
		put(tMap, r.Task, r)
		put(aMap, r.Agent, r)
	}
	return cost, unpriced, finishTotals(mMap), finishTotals(cMap), finishTotals(rMap), finishTotals(tMap), finishTotals(aMap)
}

// Stretch is what one stretch of time used.
type Stretch struct {
	At       time.Time `json:"at"`
	Requests int       `json:"requests"`
	Failed   int       `json:"failed"`
	Cached   int       `json:"cached"`
	Fresh    int       `json:"fresh"` // read, and not from a cache
	Out      int       `json:"out"`
	Cost     Money     `json:"cost"`
}

// overTime cuts the hours before now into stretches that begin on the clock's own marks where the gateway runs.
func overTime(all []Record, hours int, now time.Time) []Stretch {
	step := 24 * time.Hour
	switch {
	case hours <= 1:
		step = 2 * time.Minute
	case hours <= 24:
		step = 30 * time.Minute
	case hours <= 168:
		step = 3 * time.Hour
	}
	_, east := now.Zone()
	zone := time.Duration(east) * time.Second
	last := now.Add(zone).Truncate(step).Add(-zone)
	n := int(time.Duration(hours) * time.Hour / step)
	out := make([]Stretch, n+1)
	for i := range out {
		out[i].At = last.Add(time.Duration(i-n) * step).UTC()
	}
	for _, r := range all {
		i := int(r.At.Sub(out[0].At) / step)
		if i < 0 || i > n || r.At.Before(out[0].At) {
			continue
		}
		s := &out[i]
		if s.Requests++; r.failed() {
			s.Failed++
		}
		s.Cached, s.Fresh, s.Out, s.Cost = s.Cached+r.Cached, s.Fresh+r.In-r.Cached, s.Out+r.Out, s.Cost+r.Cost
	}
	return out
}

// meter reads what an answer used from the answer itself, in whichever API it is.
type meter struct {
	in, cached, out int
	saved           int    // of in, what was kept in a cache for later
	tells           bool   // it says what came from a cache, if only that nothing did
	cost            *Money // what a cloud says it asks for this answer
}

var usageWord = []byte(`"usage"`)

func (m *meter) read(data []byte) {
	if !bytes.Contains(data, usageWord) {
		return
	}
	type details struct {
		Cached *int `json:"cached_tokens"`
	}
	type usage struct {
		Prompt        int             `json:"prompt_tokens"`
		Completion    int             `json:"completion_tokens"`
		Details       details         `json:"prompt_tokens_details"`
		Input         int             `json:"input_tokens"`
		Output        int             `json:"output_tokens"`
		CacheRead     *int            `json:"cache_read_input_tokens"`
		CacheWrite    int             `json:"cache_creation_input_tokens"`
		ResponsesMore details         `json:"input_tokens_details"`
		Total         int             `json:"total_tokens"` // all that some say for a prompt without an answer
		Cost          json.RawMessage `json:"cost"`         // in dollars, where it is a number
	}
	var e struct {
		Usage    *usage `json:"usage"`
		Message  struct{ Usage *usage }
		Response struct{ Usage *usage }
	}
	if json.Unmarshal(data, &e) != nil {
		return
	}
	from := func(n *int) int {
		if n == nil {
			return 0
		}
		m.tells = true
		return *n
	}
	for _, u := range []*usage{e.Usage, e.Message.Usage, e.Response.Usage} {
		if u == nil {
			continue
		}
		read := from(u.CacheRead)
		if u.Prompt > 0 {
			m.in, m.cached = u.Prompt, from(u.Details.Cached)
		} else if u.Input+read+u.CacheWrite > 0 {
			m.in, m.cached, m.saved = u.Input+read+u.CacheWrite, max(read, from(u.ResponsesMore.Cached)), u.CacheWrite
		} else if u.Completion+u.Output == 0 && u.Total > 0 {
			m.in = u.Total
		}
		m.out = max(m.out, u.Completion, u.Output)
		var said Money
		if len(u.Cost) > 0 && u.Cost[0] != 'n' && json.Unmarshal(u.Cost, &said) == nil && said >= 0 {
			m.cost = &said
		}
	}
}

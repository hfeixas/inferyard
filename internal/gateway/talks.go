package gateway

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// One task of a coding tool is dozens of requests. talks says which belong together, for the log: by the name the tool
// gives its session, or else by how the conversation opens. Neither is kept, only a hash of it made with the key.
type talks struct {
	mu  sync.Mutex
	now map[string]*talk // those without a name, by their opening
}

type talk struct {
	id   string
	on   bool // it has got further than its opening
	last time.Time
}

func newTalks() *talks { return &talks{now: map[string]*talk{}} }

// sessions are the headers in which tools name theirs: Claude Code, opencode, Codex, and others that follow them.
var sessions = []string{"X-Claude-Code-Session-Id", "X-Session-Affinity", "X-Opencode-Session", "Session-Id", "Session_id", "X-Session-Id"}

func sessionOf(h http.Header, top map[string]json.RawMessage) string {
	for _, name := range sessions {
		if s := h.Get(name); s != "" {
			return s
		}
	}
	if key := top["prompt_cache_key"]; len(key) > 4 {
		return string(key)
	}
	return ""
}

func (t *talks) of(k Key, h http.Header, top map[string]json.RawMessage) string {
	sum := hmac.New(sha256.New, []byte(k.Hash+k.ID))
	if s := sessionOf(h, top); s != "" {
		sum.Write([]byte(s))
		return "s" + hex.EncodeToString(sum.Sum(nil)[:8])
	}
	parts, more := begins(top)
	some := false
	for _, p := range parts {
		sum.Write(p)
		sum.Write([]byte{0})
		some = some || len(p) > 0
	}
	if !some {
		return ""
	}
	opening, now := hex.EncodeToString(sum.Sum(nil)[:8]), time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	is := t.now[opening]
	if is == nil || !more && (is.on || now.Sub(is.last) > 2*time.Minute) { // the same words again are another conversation
		t.trim(now)
		is = &talk{id: opening + "." + strconv.FormatInt(now.UnixMilli(), 36)}
		t.now[opening] = is
	}
	is.on, is.last = is.on || more, now
	return is.id
}

func (t *talks) trim(now time.Time) {
	for _, most := range []time.Duration{24 * time.Hour, time.Hour, 0} {
		if len(t.now) < 10000 {
			return
		}
		maps.DeleteFunc(t.now, func(_ string, is *talk) bool { return now.Sub(is.last) >= most })
	}
}

// remember takes a request from the log, so that a conversation goes on as itself after the gateway was started again.
func (t *talks) remember(r Record) {
	if opening, _, unnamed := strings.Cut(r.Talk, "."); unnamed {
		t.mu.Lock()
		t.now[opening] = &talk{id: r.Talk, last: r.At}
		t.mu.Unlock()
	}
}

// Talk is one conversation: what all its requests came to.
type Talk struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`   // of its first request
	Last     time.Time `json:"last"` // of the end of its latest
	Client   string    `json:"client"`
	Run      string    `json:"run,omitempty"`
	Task     string    `json:"task,omitempty"`
	Names    []string  `json:"names"`
	Models   []string  `json:"models"`
	Requests int       `json:"requests"`
	Failed   int       `json:"failed"`
	Trials   []string  `json:"trials,omitempty"` // the names for which a model on trial answered in it
	In       int       `json:"in"`
	Cached   int       `json:"cached"`
	Out      int       `json:"out"`
	Cost     Money     `json:"cost"`
	Unpriced int       `json:"unpriced,omitempty"`
	Ms       int       `json:"ms"`               // that models worked on it
	Again    int       `json:"again,omitempty"`  // tokens it read once more, though a server had them in its cache
	Losses   int       `json:"losses,omitempty"` // the requests in which that happened

	names, models map[string]int
}

func (t *Talk) add(r *Record) {
	end := r.At.Add(time.Duration(r.Ms) * time.Millisecond)
	if t.Requests++; t.At.IsZero() || r.At.Before(t.At) {
		t.At = r.At
	}
	if end.After(t.Last) {
		t.Last = end
	}
	if r.Trial == trialNew && !slices.Contains(t.Trials, r.Asked) {
		t.Trials = append(t.Trials, r.Asked)
	}
	if r.failed() {
		t.Failed++
	}
	t.Client, t.Run, t.Task = r.Client, cmp.Or(t.Run, r.Run), cmp.Or(t.Task, r.Task)
	t.In, t.Cached, t.Out, t.Ms = t.In+r.In, t.Cached+r.Cached, t.Out+r.Out, t.Ms+r.Ms
	t.Cost, t.Unpriced = t.Cost+r.Cost, t.Unpriced+r.unpriced()
	if r.Again != nil {
		t.Again, t.Losses = t.Again+r.Again.Tokens, t.Losses+1
	}
	t.names[r.Asked]++
	t.models[r.Model]++
}

// most lists what was used, the most used first.
func most(used map[string]int) []string {
	delete(used, "")
	return slices.AppendSeq([]string{}, slices.Values(slices.SortedFunc(maps.Keys(used), func(a, b string) int { return cmp.Or(used[b]-used[a], cmp.Compare(a, b)) }))) // never null
}

// conversations lists those that went on in a period, each whole, the latest first.
func (g *Gateway) conversations(w http.ResponseWriter, r *http.Request) {
	out, q := map[string]any{}, r.URL.Query()
	only, ok := g.counts(w, r, out)
	if !ok {
		return
	}
	since, until := period(q)
	in, by := map[string]bool{}, map[string]*Talk{}
	g.ledger.back(since, func(x *Record) {
		if x.Talk != "" && (only == "" || x.Key == only) && x.At.Before(until) {
			in[x.Talk] = true
		}
	})
	if len(in) > 0 {
		g.ledger.back(time.Time{}, func(x *Record) {
			if in[x.Talk] {
				if by[x.Talk] == nil {
					by[x.Talk] = &Talk{ID: x.Talk, names: map[string]int{}, models: map[string]int{}}
				}
				by[x.Talk].add(x)
			}
		})
	}
	seen, aliases := newSeen(), g.store.Aliases()
	found, failed := []*Talk{}, 0
	needle := strings.ToLower(strings.TrimSpace(q.Get("search")))
	for _, t := range by {
		t.Names, t.Models = most(t.names), most(t.models)
		names := make([]string, len(t.Names))
		for i, name := range t.Names {
			names[i] = shownAs(aliases, name)
		}
		seen.add(names, t.Client, t.Models)
		is := func(k string, all ...string) bool { return q.Get(k) == "" || slices.Contains(all, q.Get(k)) }
		if !is("name", names...) || !is("tool", t.Client) || !is("model", t.Models...) || q.Get("trial") != "" && !slices.ContainsFunc(t.Trials, func(name string) bool { return shownAs(aliases, name) == q.Get("trial") }) {
			continue
		}
		if !searchMatch(needle, append(names, t.Client, t.Run, t.Task)...) && !slices.ContainsFunc(t.Models, func(v string) bool { return searchMatch(needle, v) }) {
			continue
		}
		if t.Failed > 0 {
			failed++
		} else if q.Get("failed") != "" {
			continue
		}
		if q.Get("again") != "" && t.Again == 0 {
			continue
		}
		found = append(found, t)
	}
	slices.SortFunc(found, func(a, b *Talk) int { return cmp.Or(b.Last.Compare(a.Last), cmp.Compare(a.ID, b.ID)) })
	seen.into(out)
	from := min(number(q, "from", 0, 0), len(found))
	out["total"], out["failed"], out["conversations"] = len(found), failed, found[from:min(len(found), from+min(200, number(q, "limit", 1, 50)))]
	reply(w, out)
}

package gateway

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Whoever set a limit is told when most of it is used and when it is reached, once each for the day or month it is for.

const (
	nearly    = 0.8                // of a limit
	soon      = 3 * 24 * time.Hour // before a key ends
	limitNear = "near"
	limitFull = "full"
)

// quota is one limit for a day or a month, and what has been used of it.
type quota struct {
	scope, name string
	kind        string // tokens, cloud, money or month
	used, most  int64  // tokens, or billionths of a dollar
	refused     bool   // a request was turned away because of it, though a smaller one may still fit
	term        int    // the day or month
	ends        time.Time
}

func (q quota) dollars() bool { return q.kind == "money" || q.kind == "month" }

func (q quota) amount(n int64) string {
	if q.dollars() {
		return Money(n).String()
	}
	return commas(int(n))
}

func (q quota) state() string {
	switch {
	case q.used >= q.most || q.refused:
		return limitFull
	case float64(q.used) >= nearly*float64(q.most):
		return limitNear
	}
	return nameReady
}

// text says how it is, to whoever set the limit.
func (q quota) text(now time.Time) string {
	what := map[string]string{"tokens": " tokens", "cloud": " cloud tokens"}[q.kind]
	when, verb := "today", "used"
	if q.kind == "month" {
		when = "this month"
	}
	if q.dollars() {
		verb = "spent"
	}
	one := strings.HasPrefix(q.scope, "machine ") || strings.HasPrefix(q.scope, "model ")
	said := fmt.Sprintf("%s has %s %s of its %s%s for %s.", q.name, verb, q.amount(q.used), q.amount(q.most), what, when)
	if q.state() != limitFull {
		return said
	}
	switch {
	case q.used >= q.most:
		said = fmt.Sprintf("%s has %s all of its %s%s for %s.", q.name, verb, q.amount(q.most), what, when)
		if one {
			said += " New requests go to the next choice."
		}
	case one:
		said += " Requests that could go past that are sent to the next choice."
	default:
		said += " A request that could have gone past that was refused."
	}
	return said + " " + until(now, q.ends)
}

// quotas lists every limit for a day or a month that is set.
func (g *Gateway) quotas(now time.Time) (all []quota) {
	add := func(id, name string, l Limits) {
		u, _ := g.gate.today(id)
		day, month := dayOf(now), monthOf(now)
		cloud := 0
		if l.Cloud != nil {
			cloud = *l.Cloud
		}
		for _, q := range []quota{
			{kind: "tokens", used: int64(u.Tokens), most: int64(l.Tokens), term: day, ends: endOf(now)},
			{kind: "cloud", used: int64(u.Cloud), most: int64(cloud), term: day, ends: endOf(now)},
			{kind: "money", used: int64(u.Money), most: int64(l.Money), term: day, ends: endOf(now)},
			{kind: "month", used: int64(u.Month), most: int64(l.Month), term: month, ends: endOfMonth(now)},
		} {
			if q.most > 0 {
				q.scope, q.name = id, name
				q.refused = g.gate.shut(id, q.kind) == shut{q.term, q.most}
				all = append(all, q)
			}
		}
	}
	rules := g.store.Limits()
	for id, rule := range rules {
		switch {
		case id == everything:
			add(id, "Everything together", rule.Limits)
		case id != eachKey:
			add(id, rule.Name, rule.Limits)
		}
	}
	for _, k := range g.store.Keys() {
		if !k.over() {
			add(keyScope(k.ID), k.Name, k.Limits.or(rules[eachKey].Limits))
		}
	}
	return all
}

// nearing adds the limits, and the keys that end soon, to what is watched.
func (g *Gateway) nearing(now time.Time, out map[string]thing) {
	for _, q := range g.quotas(now) {
		out["limit "+q.scope+" "+q.kind] = thing{Kind: "limit", scope: q.scope, limit: q.kind, Name: q.name, Most: q.most, Term: q.term, state: q.state(), text: q.text(now)}
	}
	for _, k := range g.store.Keys() {
		if k.Until.IsZero() {
			continue
		}
		t := thing{Kind: "key", scope: keyScope(k.ID), limit: "until", Name: k.Name, Most: k.Until.Unix(), state: nameReady}
		last := k.Until.Add(-time.Second).In(now.Location()).Format("Monday 2 January") // a key lasts to the end of its last day
		switch {
		case !now.Before(k.Until):
			t.state, t.text = limitFull, "The key "+k.Name+" has stopped working. Its last day was "+last+"."
		case k.Until.Sub(now) <= soon:
			t.state, t.text = limitNear, "The key "+k.Name+" stops working after "+last+"."
		}
		out["key "+k.ID] = t
	}
}

// Tight is a limit that is nearly used up or reached, or a key in its last days, as the page shows it.
type Tight struct {
	Of    string `json:"of"`    // whose: "all", "key …", "machine …" or "model …"
	Limit string `json:"limit"` // tokens, cloud, money, month or until
	State string `json:"state"` // near or full
	Text  string `json:"text"`
}

// tight lists those, the ones that are reached first.
func (g *Gateway) tight() []Tight {
	all, out := map[string]thing{}, []Tight{}
	g.nearing(g.gate.now(), all)
	for _, state := range []string{limitFull, limitNear} {
		for _, id := range slices.Sorted(maps.Keys(all)) {
			if t := all[id]; t.state == state && !(t.Kind == "key" && state == limitFull) { // one that ended is no news for ever
				out = append(out, Tight{t.scope, t.limit, t.state, t.text})
			}
		}
	}
	return out
}

var grade = map[string]int{nameReady: 0, limitNear: 1, limitFull: 2}

// settled says that nobody needs to hear of a limit now: it is no nearer than was told, its owner has just set it, or
// another day or month has begun. changed says that there is something to write down.
func (was *thing) settled(is thing) (quiet, changed bool) {
	if was.Most != is.Most {
		was.Most, was.Term, was.Told, changed = is.Most, is.Term, is.state, true
	}
	if was.Term != is.Term {
		was.Term, was.Told, changed = is.Term, nameReady, true
	}
	return grade[is.state] <= grade[was.Told], changed
}

// shut is a limit that turned a request away before it was all used: in which day or month, and how high it was.
type shut struct {
	term int
	most int64
}

func (t *gate) shut(id, kind string) shut {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.of(id).shut[kind]
}

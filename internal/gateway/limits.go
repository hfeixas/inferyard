package gateway

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Limits are what a key may do. Without any, it may do everything a tool can.
type Limits struct {
	Models []string  `json:"models,omitempty"` // what it may ask for; one may end in *
	AtOnce int       `json:"atOnce,omitempty"` // requests running at the same time
	Tokens int       `json:"tokens,omitempty"` // a day, read fresh and written
	Cloud  *int      `json:"cloud,omitempty"`  // a day at clouds, those from a cache too, as clouds charge for them; 0 is never
	Until  time.Time `json:"until,omitzero"`
}

func (l Limits) any() bool {
	return len(l.Models) > 0 || l.AtOnce > 0 || l.Tokens > 0 || l.Cloud != nil || !l.Until.IsZero()
}

func (l Limits) over() bool { return !l.Until.IsZero() && !time.Now().Before(l.Until) }

// tidy checks limits that came from outside.
func (l *Limits) tidy() error {
	var models []string
	for _, m := range l.Models {
		if m = strings.TrimSpace(m); m != "" && !slices.Contains(models, m) {
			models = append(models, m)
		}
	}
	l.Models = models
	switch {
	case len(models) > 200 || slices.ContainsFunc(models, func(m string) bool { return len(m) > 200 }):
		return errors.New("a key can be limited to at most 200 models")
	case l.AtOnce < 0 || l.Tokens < 0 || (l.Cloud != nil && *l.Cloud < 0):
		return errors.New("a limit can't be below zero")
	}
	return nil
}

// names says whether a name is among those the key may ask for. With "auto" comes every "auto:code" too.
func (l Limits) names(name string) bool {
	return slices.ContainsFunc(l.Models, func(m string) bool {
		if start, open := strings.CutSuffix(m, "*"); open {
			return len(name) >= len(start) && strings.EqualFold(name[:len(start)], start)
		}
		return strings.EqualFold(m, name) || (strings.EqualFold(m, Auto) && strings.HasPrefix(strings.ToLower(name), Auto+":"))
	})
}

// may says whether the key may ask for a name. A model it may use, it may also use on a machine of its choice.
func (l Limits) may(name string, all []backend) bool {
	return len(l.Models) == 0 || l.names(name) || slices.ContainsFunc(all, func(b backend) bool {
		return strings.EqualFold(b.name+"/"+b.model.ID, name) && l.names(b.model.ID)
	})
}

// refusal is a limit that was reached: which one, and when it ends.
type refusal struct {
	status  int
	kind    string
	short   string // for the log
	message string // for the client
	again   time.Duration
	quota   bool // asking again soon is no use
}

func (r *refusal) headers(h http.Header) {
	if r.again > 0 {
		h.Set("Retry-After", strconv.Itoa(int(r.again/time.Second)+1))
	}
	if r.quota || r.status == 403 {
		h.Set("X-Should-Retry", "false") // read by OpenAI's and Anthropic's own packages
	}
}

// Use is what a key has used today, and is using now.
type Use struct {
	Requests int `json:"requests"`
	Refused  int `json:"refused"` // for going past a limit
	Tokens   int `json:"tokens"`
	Cloud    int `json:"cloud"`
	Now      int `json:"now"`

	held, heldCloud int // what the requests running now may come to
	told            map[string]time.Time
}

// gate counts what each key uses, and holds it to its limits. A day is a calendar day where the gateway runs.
type gate struct {
	mu   sync.Mutex
	ends time.Time // of the day being counted
	use  map[string]*Use
	now  func() time.Time
	wait time.Duration // for a place, when all are taken: a client's next request often comes just before its last one is over
}

func newGate() *gate {
	return &gate{use: map[string]*Use{}, now: time.Now, wait: time.Second}
}

func endOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, t.Location())
}

// of is a key's use, with yesterday's forgotten. The gate is locked.
func (t *gate) of(id string) *Use {
	if now := t.now(); !now.Before(t.ends) {
		t.ends = endOf(now)
		for _, u := range t.use {
			u.Requests, u.Refused, u.Tokens, u.Cloud = 0, 0, 0, 0
		}
	}
	u := t.use[id]
	if u == nil {
		u = &Use{told: map[string]time.Time{}}
		t.use[id] = u
	}
	return u
}

// today is what a key has used, and when the day ends.
func (t *gate) today(id string) (Use, time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	u := *t.of(id)
	return u, t.ends
}

// count adds a finished request to the day it ended in, if that is today. The gate is locked.
func (t *gate) count(r Record) {
	u := t.of(r.Key)
	if ended := r.At.Add(time.Duration(r.Ms) * time.Millisecond); r.Key == "" || !endOf(ended.In(t.ends.Location())).Equal(t.ends) {
		return
	}
	if r.Limit != "" {
		u.Refused++
		return
	}
	u.Requests++
	u.Tokens += r.In - r.Cached + r.Out + r.About
	u.Cloud += r.Cloud
}

// remember counts a request from the log, when the gateway starts.
func (t *gate) remember(r Record) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.count(r)
}

// tell counts a refusal, and says whether it should go in the log too: a client that keeps asking shouldn't fill it.
func (t *gate) tell(id, kind string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	u := t.of(id)
	u.Refused++
	if t.now().Sub(u.told[kind]) < time.Minute {
		return false
	}
	u.told[kind] = t.now()
	return true
}

// pass is a request's place among those its key has running.
type pass struct {
	t          *gate
	key        Key
	n          func() need
	size, most int
}

// enter lets a request in, or says which limit it has reached.
func (t *gate) enter(k Key, n func() need, gone <-chan struct{}) (*pass, *refusal) {
	p := &pass{t: t, key: k, n: n}
	if k.Tokens > 0 {
		p.size = n().most()
	}
	for until := time.Now().Add(t.wait); ; {
		full, stop := t.try(p)
		if !full || stop == nil || time.Now().After(until) {
			return p, stop
		}
		select {
		case <-gone:
			return p, stop
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (t *gate) try(p *pass) (full bool, stop *refusal) {
	t.mu.Lock()
	defer t.mu.Unlock()
	u, k := t.of(p.key.ID), p.key
	if k.Tokens > 0 && u.Tokens >= k.Tokens {
		return false, &refusal{status: 429, kind: "tokens", quota: true, again: t.ends.Sub(t.now()), short: "Its key has used its tokens for today.",
			message: fmt.Sprintf("This key has used its %s tokens for today. %s", commas(k.Tokens), t.later())}
	}
	if k.Tokens > 0 && u.Tokens+u.held >= k.Tokens {
		return true, &refusal{status: 429, kind: "tokens", again: 5 * time.Second, short: "Its key's running requests may use the rest of its tokens for today.",
			message: fmt.Sprintf("The requests this key has running may use the rest of its %s tokens for today. Ask again when they are done.", commas(k.Tokens))}
	}
	if k.AtOnce > 0 && u.Now >= k.AtOnce {
		what := fmt.Sprintf("%d requests", k.AtOnce)
		if k.AtOnce == 1 {
			what = "1 request"
		}
		return true, &refusal{status: 429, kind: "at once", again: 2 * time.Second, short: "Its key already has " + what + " running.",
			message: fmt.Sprintf("This key may have %s running at once, and it has. Ask again when one is done.", what)}
	}
	u.Now++
	u.held += p.size
	return false, nil
}

// cloud asks for room to use a cloud. Money is spent there, so a request must fit in what is left as far as can be told.
func (p *pass) cloud(name string) *refusal {
	if p.key.Cloud == nil || p.most > 0 {
		return nil
	}
	limit, most := *p.key.Cloud, p.n().most()
	p.t.mu.Lock()
	defer p.t.mu.Unlock()
	u := p.t.of(p.key.ID)
	only := fmt.Sprintf("%q can only go to a cloud right now, and ", name)
	switch {
	case limit == 0:
		return &refusal{status: 403, kind: "cloud", short: "Its key may not use clouds.", message: only + "this key may not use clouds."}
	case u.Cloud >= limit:
		return &refusal{status: 429, kind: "cloud", quota: true, again: p.t.ends.Sub(p.t.now()), short: "Its key has used its cloud tokens for today.",
			message: only + fmt.Sprintf("this key has used its %s cloud tokens for today. %s", commas(limit), p.t.later())}
	case u.Cloud+u.heldCloud+most > limit:
		return &refusal{status: 429, kind: "cloud", quota: true, again: p.t.ends.Sub(p.t.now()), short: "It could go past its key's cloud tokens for today.",
			message: only + fmt.Sprintf("this request could take %s tokens. This key has %s of its %s cloud tokens left for today. %s", commas(most), commas(max(0, limit-u.Cloud-u.heldCloud)), commas(limit), p.t.later())}
	}
	p.most = most
	u.heldCloud += most
	return nil
}

// leave gives the place back and counts what was used, in one step: nothing slips in between.
func (p *pass) leave(r Record) {
	p.t.mu.Lock()
	defer p.t.mu.Unlock()
	u := p.t.of(p.key.ID)
	u.Now--
	u.held -= p.size
	u.heldCloud -= p.most
	if r.Limit == "" { // a refusal has been counted
		p.t.count(r)
	}
}

// later says when the day's tokens start again.
func (t *gate) later() string {
	left := t.ends.Sub(t.now()).Round(time.Minute)
	in := fmt.Sprintf("%d minutes", max(1, int(left.Minutes())))
	if left >= 2*time.Hour {
		in = fmt.Sprintf("%d hours", int(left.Round(time.Hour).Hours()))
	}
	return "It starts again at " + t.ends.Format("15:04 MST") + ", in " + in + "."
}

func commas(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// client is the key a request came with, or what is wrong with it.
func (g *Gateway) client(r *http.Request) (Key, string) {
	k, ok := g.store.Client(keyOf(r))
	switch {
	case !ok:
		return Key{}, "This gateway doesn't know that key. Make one on its Connect page."
	case k.over():
		return Key{}, "This key stopped working on " + k.Until.Local().Format("2 January 2006 at 15:04") + ". It can be given more time on the gateway's Connect page."
	}
	return k, ""
}

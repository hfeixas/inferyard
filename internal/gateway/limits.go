package gateway

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

// Limits are what a key, a machine, a model or everything together may use. What is zero has no limit. Models and Until are
// for keys alone.
type Limits struct {
	Models    []string  `json:"models,omitempty"`    // what it may ask for; one may end in *
	AtOnce    int       `json:"atOnce,omitempty"`    // requests running at the same time
	PerMinute int       `json:"perMinute,omitempty"` // requests started in any 60 seconds
	Tokens    int       `json:"tokens,omitempty"`    // a day, read fresh and written
	Cloud     *int      `json:"cloud,omitempty"`     // a day at clouds, those from a cache too, as clouds charge for them; 0 is never
	Money     Money     `json:"money,omitempty"`     // dollars a day
	Month     Money     `json:"month,omitempty"`     // and a month
	Until     time.Time `json:"until,omitzero"`
}

// none, for a key, is no limit even where every key has one.
const none = -1

func (l Limits) any() bool {
	return len(l.Models) > 0 || l.AtOnce > 0 || l.PerMinute > 0 || l.Tokens > 0 || l.Money > 0 || l.Month > 0 || (l.Cloud != nil && *l.Cloud >= 0) || !l.Until.IsZero()
}

func (l Limits) empty() bool {
	return len(l.Models) == 0 && l.AtOnce == 0 && l.PerMinute == 0 && l.Tokens == 0 && l.Money == 0 && l.Month == 0 && l.Cloud == nil && l.Until.IsZero()
}

func (l Limits) over() bool { return !l.Until.IsZero() && !time.Now().Before(l.Until) }

// or is a key's own limits and, for what it has none of its own, those every key has.
func (l Limits) or(each Limits) Limits {
	pick := func(own, rest int) int {
		if own == 0 {
			own = rest
		}
		return max(own, 0)
	}
	l.AtOnce, l.PerMinute, l.Tokens = pick(l.AtOnce, each.AtOnce), pick(l.PerMinute, each.PerMinute), pick(l.Tokens, each.Tokens)
	l.Money, l.Month = Money(pick(int(l.Money), int(each.Money))), Money(pick(int(l.Month), int(each.Month)))
	if l.Cloud == nil {
		l.Cloud = each.Cloud
	}
	if l.Cloud != nil && *l.Cloud < 0 {
		l.Cloud = nil
	}
	return l
}

// tidy checks limits that came from outside. least is what a number may be at least: none for a key, or else 0.
func (l *Limits) tidy(least int) error {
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
	case min(l.AtOnce, l.PerMinute, l.Tokens) < least || (l.Cloud != nil && *l.Cloud < least) || min(l.Money, l.Month) < Money(least)*dollar:
		return errors.New("a limit can't be below zero")
	case l.PerMinute > 10000:
		return errors.New("more than 10,000 requests a minute is no limit: leave it out")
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

// scope is something that has limits, or could have.
type scope struct {
	id string // "all", "key …", "machine …" or "model …"
	Limits
	who  string // in a sentence for the client: "this key"
	name string // in the log: "Its key"
	paid bool   // it is a model at a cloud, so it can't be used at all once its dollars are spent
}

const everything = "all"

func keyScope(id string) string      { return "key " + id }
func machineScope(id string) string  { return "machine " + id }
func modelScope(model string) string { return "model " + strings.ToLower(model) }
func startCase(who string) string    { return strings.Replace(who, "this ", "This ", 1) }
func machineAt(place string) string  { return place[:max(0, strings.LastIndexByte(place, ':'))] }

// asker is what a request of a key counts for, wherever it goes.
func (st *Store) asker(k Key) []scope {
	all := st.Limits()
	return []scope{{id: everything, Limits: all[everything].Limits, who: "this gateway", name: "The gateway"},
		{id: keyScope(k.ID), Limits: k.Limits.or(all[eachKey].Limits), who: "this key", name: "Its key"}}
}

// countsTokens says whether a request of a key may count towards a limit of tokens somewhere.
func (st *Store) countsTokens(k Key) bool {
	if k.any() {
		return true
	}
	for _, r := range st.Limits() {
		if r.Tokens > 0 || r.Cloud != nil || r.Money > 0 || r.Month > 0 {
			return true
		}
	}
	return false
}

// server is what a request counts for at one model on one machine.
func server(rules map[string]Rule, b backend) []scope {
	m, x := machineScope(b.machine), modelScope(b.model.ID)
	return []scope{{id: m, Limits: rules[m].Limits, who: b.name, name: b.name}, {x, rules[x].Limits, b.model.ID, b.model.ID, b.cloud()}}
}

// refusal is a limit that was reached: whose, which one, and when it ends.
type refusal struct {
	status  int
	kind    string
	on      string // the scope's id
	short   string // for the log
	message string // for the client
	again   time.Duration
	quota   bool   // asking again soon is no use
	of      string // the limit that has too little left for this request, though it isn't all used
	shut    shut
}

func (r *refusal) headers(h http.Header) {
	if r.again > 0 {
		h.Set("Retry-After", strconv.Itoa(seconds(r.again)))
	}
	if r.quota || r.status == 403 {
		h.Set("X-Should-Retry", "false") // read by OpenAI's and Anthropic's own packages
	}
}

func (r *refusal) code() string {
	if r.quota {
		return "insufficient_quota"
	}
	return ""
}

// Use is what something with limits has used today, is using now, and used before: what a good limit is judged by.
type Use struct {
	Day
	Now    int `json:"now"`
	Minute int `json:"minute"` // requests started in the last one
	// The most in one of the last seven days, today left out.
	Busiest      int   `json:"busiest"`
	BusiestCloud int   `json:"busiestCloud"`
	BusiestMoney Money `json:"busiestMoney"`
	// What clouds asked for this month, and the last.
	Month     Money `json:"month"`
	LastMonth Money `json:"lastMonth"`
	// The most since the gateway started.
	Peak       int `json:"peak"`
	PeakMinute int `json:"peakMinute"`
}

// Day is what was used in one.
type Day struct {
	Requests int   `json:"requests"`
	Refused  int   `json:"refused"` // for going past a limit
	Tokens   int   `json:"tokens"`
	Cloud    int   `json:"cloud"`
	Money    Money `json:"money"`
}

// load is what running requests may come to.
type load struct {
	Now   int   `json:"now"` // how many there are
	Held  int   `json:"held,omitempty"`
	Cloud int   `json:"cloud,omitempty"` // tokens at clouds
	Money Money `json:"money,omitempty"`
}

func (l load) plus(o load, by int) load {
	return load{l.Now + by*o.Now, l.Held + by*o.Held, l.Cloud + by*o.Cloud, l.Money + Money(by)*o.Money}
}

// runs is what this gateway's own requests may come to, by scope.
func (t *gate) runs() map[string]load {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]load{}
	for id, a := range t.all {
		if own := a.load.plus(a.before, -1); own != (load{}) {
			out[id] = own
		}
	}
	return out
}

// elsewhere counts what the gateways before this one still run, in place of what they ran when last heard of.
func (t *gate) elsewhere(still map[string]load) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id := range still {
		t.of(id)
	}
	for id, a := range t.all {
		a.load, a.before = a.load.plus(a.before, -1).plus(still[id], 1), still[id]
	}
	t.admit()
}

// account is what the gate knows of one scope.
type account struct {
	name             string // as last seen in a request
	days             map[int]*Day
	months           map[int]Money
	load                         // of everything that runs
	before           load        // of that, what an earlier gateway still finishes
	starts           []time.Time // in the last minute
	peak, peakMinute int
	told             map[string]time.Time
	shut             map[string]shut // by the kind of limit
}

func dayOf(t time.Time) int { y, m, d := t.Date(); return y*10000 + int(m)*100 + d }

func monthOf(t time.Time) int { return dayOf(t) / 100 }

func monthBefore(t time.Time) int { return monthOf(t.AddDate(0, 0, -t.Day())) }

func (a *account) day(n int) *Day {
	d := a.days[n]
	if d == nil {
		d = &Day{}
		a.days[n] = d
	}
	return d
}

func (a *account) minute(now time.Time) int {
	i := 0
	for i < len(a.starts) && now.Sub(a.starts[i]) >= time.Minute {
		i++
	}
	a.starts = a.starts[i:]
	return len(a.starts)
}

// gate counts what everything uses, and holds it to its limits. A day is a calendar day where the gateway runs.
type gate struct {
	mu   sync.Mutex
	all  map[string]*account
	line []*hold // those waiting for a place, first come first served
	now  func() time.Time
	wait time.Duration // for a place, when a key has all of its taken: a client's next request often comes just before its last one is over
}

func newGate() *gate { return &gate{all: map[string]*account{}, now: time.Now, wait: time.Second} }

func endOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, t.Location())
}

func endOfMonth(t time.Time) time.Time {
	y, m, _ := t.Date()
	return time.Date(y, m+1, 1, 0, 0, 0, 0, t.Location())
}

// of is a scope's account. The gate is locked.
func (t *gate) of(id string) *account {
	a := t.all[id]
	if a == nil {
		a = &account{days: map[int]*Day{}, months: map[int]Money{}, told: map[string]time.Time{}, shut: map[string]shut{}}
		t.all[id] = a
	}
	return a
}

// today is what a scope has used, and when the day ends.
func (t *gate) today(id string) (Use, time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	return t.of(id).use(now), endOf(now)
}

func (a *account) use(now time.Time) Use {
	n, old := dayOf(now), dayOf(now.AddDate(0, 0, -7))
	u := Use{Day: *a.day(n), Now: a.Now, Minute: a.minute(now), Peak: a.peak, PeakMinute: a.peakMinute, Month: a.months[monthOf(now)], LastMonth: a.months[monthBefore(now)]}
	maps.DeleteFunc(a.months, func(m int, _ Money) bool { return m < monthBefore(now) })
	for k, d := range a.days {
		switch {
		case k < old:
			delete(a.days, k)
		case k != n:
			u.Busiest, u.BusiestCloud = max(u.Busiest, d.Tokens), max(u.BusiestCloud, d.Cloud)
			u.BusiestMoney = max(u.BusiestMoney, d.Money)
		}
	}
	return u
}

// seen lists the scopes of a kind that anything is known of, by the names they went by.
func (t *gate) seen(kind string) map[string]string {
	t.mu.Lock()
	defer t.mu.Unlock()
	n, out := dayOf(t.now()), map[string]string{}
	for id, a := range t.all {
		if d := a.days[n]; strings.HasPrefix(id, kind+" ") && a.name != "" && d != nil && d.Requests+d.Refused+a.Now > 0 {
			out[id] = a.name
		}
	}
	return out
}

// count adds a finished request to the day and the month it ended in. The gate is locked.
func (t *gate) count(r Record) {
	now := t.now()
	ended := r.At.Add(time.Duration(r.Ms) * time.Millisecond).In(now.Location())
	n, month, lately := dayOf(ended), monthOf(ended), now.Sub(r.At) < 8*24*time.Hour
	if !lately && (r.Cost == 0 || month < monthBefore(now)) {
		return
	}
	if r.Limit != "" {
		for _, id := range turnedBy(r.Key, r.By) {
			t.of(id).day(n).Refused++
		}
		return
	}
	add := func(id, name string) {
		a := t.of(id)
		a.name = first(name, a.name)
		if a.months[month] += r.Cost; !lately {
			return
		}
		d := a.day(n)
		d.Requests++
		d.Tokens += r.In - r.Cached + r.Out + r.About
		d.Cloud += r.Cloud
		d.Money += r.Cost
	}
	add(everything, "")
	if r.Key != "" {
		add(keyScope(r.Key), r.Client)
	}
	if r.Model != "" {
		add(modelScope(r.Model), r.Model)
		add(machineScope(machineAt(r.Place)), r.Machine)
	}
}

// turnedBy is whom a refusal counts for: the key that asked, and what had reached its limit.
func turnedBy(key, by string) []string {
	if by == "" || by == keyScope(key) {
		return []string{keyScope(key)}
	}
	return []string{keyScope(key), by}
}

// remember counts a request from the log, when the gateway starts.
func (t *gate) remember(r Record) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.count(r)
}

// tell counts a refusal, and says whether it should go in the log too: a client that keeps asking shouldn't fill it.
func (t *gate) tell(key string, stop *refusal) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	for _, id := range turnedBy(key, stop.on) {
		t.of(id).day(dayOf(now)).Refused++
	}
	t.unfit(stop)
	told, what := t.of(keyScope(key)).told, stop.on+" "+stop.kind
	if now.Sub(told[what]) < time.Minute {
		return false
	}
	told[what] = now
	return true
}

// unfit remembers that a limit had too little left for a request, though it isn't all used. The gate is locked.
func (t *gate) unfit(stop *refusal) {
	if stop.of != "" {
		t.of(stop.on).shut[stop.of] = stop.shut
	}
}

// hold is a request's place in everything it counts for.
type hold struct {
	t     *gate
	on    []scope
	size  int   // tokens it may come to
	most  int   // the same at a cloud, once it may go to one
	bill  Money // what it may cost there
	ready chan struct{}
	in    bool
	stop  *refusal // why it isn't in: for good once ready is closed, or for now
	also  []*hold  // its places at the servers it was sent to
}

// queue asks for a place. The hold is ready at once unless it must wait for others to leave.
func (t *gate) queue(on []scope, n func() need) *hold {
	h := &hold{t: t, on: on, ready: make(chan struct{})}
	if slices.ContainsFunc(on, func(s scope) bool { return s.Tokens > 0 }) {
		h.size = n().most()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.line = append(t.line, h)
	t.admit()
	return h
}

func (h *hold) waiting() bool {
	select {
	case <-h.ready:
		return false
	default:
		return true
	}
}

// wait waits for a place for as long as patience says, or for good when it is below zero, and says why there is none.
func (h *hold) wait(patience time.Duration, gone <-chan struct{}) *refusal {
	var enough <-chan time.Time
	if patience >= 0 {
		timer := time.NewTimer(patience)
		defer timer.Stop()
		enough = timer.C
	}
	look := time.NewTicker(100 * time.Millisecond) // a minute passes without anyone leaving
	defer look.Stop()
	for {
		select {
		case <-h.ready:
			return h.stop
		case <-look.C:
			h.t.mu.Lock()
			h.t.admit()
			h.t.mu.Unlock()
		case <-enough:
			return h.giveUp()
		case <-gone:
			return h.giveUp()
		}
	}
}

func (h *hold) giveUp() *refusal {
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	h.t.line = slices.DeleteFunc(h.t.line, func(o *hold) bool { return o == h })
	return h.stop
}

// admit lets in everyone in the line who may, in order. Whether a place is free is the same question for all who want it,
// so nobody passes someone waiting for the same one. The gate is locked.
func (t *gate) admit() {
	t.line = slices.DeleteFunc(t.line, func(h *hold) bool {
		var soon bool
		if h.stop, soon = t.check(h.on); soon {
			return false
		}
		if h.stop == nil {
			h.in = true
			now := t.now()
			for _, s := range h.on {
				a := t.of(s.id)
				a.load = a.load.plus(load{Now: 1, Held: h.size}, 1)
				a.starts = append(a.starts, now)
				a.peak, a.peakMinute = max(a.peak, a.Now), max(a.peakMinute, a.minute(now))
			}
		}
		close(h.ready)
		return true
	})
}

// check says which limit is reached, if any, and whether waiting a little may help. The gate is locked.
func (t *gate) check(on []scope) (stop *refusal, soon bool) {
	now := t.now()
	for _, s := range on {
		a := t.of(s.id)
		d := a.day(dayOf(now))
		if s.Tokens > 0 && d.Tokens >= s.Tokens {
			return &refusal{status: 429, kind: "tokens", on: s.id, quota: true, again: endOf(now).Sub(now), short: s.name + " has used its tokens for today.",
				message: fmt.Sprintf("%s has used its %s tokens for today. %s", startCase(s.who), commas(s.Tokens), later(now))}, false
		}
		if s.paid {
			for _, l := range s.dollars(a, now) {
				if l.used >= l.most {
					return l.spent(s, now, ""), false
				}
			}
		}
		if stop != nil {
			continue
		}
		switch {
		case s.Tokens > 0 && d.Tokens+a.Held >= s.Tokens:
			stop = &refusal{status: 429, kind: "tokens", again: 5 * time.Second, short: s.name + "'s running requests may use the rest of its tokens for today.",
				message: fmt.Sprintf("The requests %s has running may use the rest of its %s tokens for today. Ask again when they are done.", s.who, commas(s.Tokens))}
		case s.AtOnce > 0 && a.Now >= s.AtOnce:
			what := requests(s.AtOnce)
			stop = &refusal{status: 429, kind: "at once", again: 2 * time.Second, short: s.name + " already has " + what + " running.",
				message: fmt.Sprintf("%s may have %s running at once, and it has. Ask again when one is done.", startCase(s.who), what)}
		case s.PerMinute > 0 && a.minute(now) >= s.PerMinute:
			left := time.Minute - now.Sub(a.starts[len(a.starts)-s.PerMinute])
			stop = &refusal{status: 429, kind: "a minute", again: left, short: s.name + " has started " + requests(s.PerMinute) + " in a minute.",
				message: fmt.Sprintf("%s may start %s a minute, and it has. Ask again in %d seconds.", startCase(s.who), requests(s.PerMinute), seconds(left))}
		default:
			continue
		}
		stop.on = s.id
	}
	return stop, stop != nil
}

func seconds(d time.Duration) int { return int(math.Ceil(d.Seconds())) }

func requests(n int) string {
	if n == 1 {
		return "1 request"
	}
	return commas(n) + " requests"
}

// full says whether another request would be turned away, or have to wait.
func (t *gate) full(on []scope) *refusal {
	t.mu.Lock()
	defer t.mu.Unlock()
	stop, _ := t.check(on)
	return stop
}

// cloud asks for room to use a cloud. Money is spent there, so a request must fit in what is left as far as can be told.
func (h *hold) cloud(name string, n func() need) *refusal {
	if h.most > 0 || !slices.ContainsFunc(h.on, func(s scope) bool { return s.Cloud != nil }) {
		return nil
	}
	most := n().most()
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	now := h.t.now()
	only := fmt.Sprintf("%q can only go to a cloud right now, and ", name)
	for _, s := range h.on {
		if s.Cloud == nil {
			continue
		}
		a, limit := h.t.of(s.id), *s.Cloud
		used := a.day(dayOf(now)).Cloud
		switch {
		case limit == 0:
			return &refusal{status: 403, kind: "cloud", on: s.id, short: s.name + " may not use clouds.", message: only + s.who + " may not use clouds."}
		case used >= limit:
			return &refusal{status: 429, kind: "cloud", on: s.id, quota: true, again: endOf(now).Sub(now), short: s.name + " has used its cloud tokens for today.",
				message: only + fmt.Sprintf("%s has used its %s cloud tokens for today. %s", s.who, commas(limit), later(now))}
		case used+most <= limit && used+a.Cloud+most > limit:
			return &refusal{status: 429, kind: "cloud", on: s.id, again: 5 * time.Second, short: s.name + "'s running requests may use the rest of its cloud tokens for today.",
				message: only + fmt.Sprintf("the requests %s has running may use the rest of its %s cloud tokens for today. Ask again when they are done.", s.who, commas(limit))}
		case used+most > limit:
			return &refusal{status: 429, kind: "cloud", on: s.id, quota: true, of: "cloud", shut: shut{dayOf(now), int64(limit)}, again: endOf(now).Sub(now), short: "It could go past the cloud tokens " + strings.Replace(s.name, "Its", "its", 1) + " has for today.",
				message: only + fmt.Sprintf("this request could take %s tokens. %s has %s of its %s cloud tokens left for today. %s", commas(most), startCase(s.who), commas(max(0, limit-used)), commas(limit), later(now))}
		}
	}
	h.most = most
	for _, s := range h.on {
		h.t.of(s.id).Cloud += most
	}
	return nil
}

// purse is one limit in dollars, and what is spent of it.
type purse struct {
	most, used Money
	kind, when string
	term       int
	ends       time.Time
}

// dollars are those that are set for a scope.
func (s scope) dollars(a *account, now time.Time) []purse {
	return slices.DeleteFunc([]purse{{s.Money, a.day(dayOf(now)).Money, "money", "today", dayOf(now), endOf(now)},
		{s.Month, a.months[monthOf(now)], "month", "this month", monthOf(now), endOfMonth(now)}}, func(l purse) bool { return l.most <= 0 })
}

func (l purse) spent(s scope, now time.Time, only string) *refusal {
	return &refusal{status: 429, kind: "money", on: s.id, quota: true, again: l.ends.Sub(now), short: s.name + " has spent its dollars for " + l.when + ".",
		message: only + fmt.Sprintf("%s has spent its %v for %s. %s", s.who, l.most, l.when, until(now, l.ends))}
}

// pay asks for room for what a request could cost at one cloud. What isn't known can't be held to a limit, so where dollars
// are limited, a model without a price isn't used.
func (h *hold) pay(name string, b backend, p *detect.Price, n func() need) *refusal {
	if !slices.ContainsFunc(h.on, func(s scope) bool { return s.Money > 0 || s.Month > 0 }) {
		return nil
	}
	only := fmt.Sprintf("%q can only go to a cloud right now, and ", name)
	if p == nil {
		return &refusal{status: 403, kind: "price", short: b.model.ID + " has no price, and there is a limit in dollars.",
			message: only + b.model.ID + " has no price, so a limit in dollars can't be kept there. Set its price on the gateway's Limits page."}
	}
	bill := worst(*p, n())
	if bill == 0 {
		return nil
	}
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	now := h.t.now()
	for _, s := range h.on {
		a := h.t.of(s.id)
		held := a.Money - h.bill
		for _, l := range s.dollars(a, now) {
			stop := l.spent(s, now, only)
			switch {
			case l.used >= l.most:
			case l.used+bill <= l.most && l.used+held+bill > l.most:
				stop.quota, stop.again = false, 5*time.Second
				stop.short = s.name + "'s running requests may cost the rest of its dollars for " + l.when + "."
				stop.message = only + fmt.Sprintf("the requests %s has running may cost the rest of its %v for %s. Ask again when they are done.", s.who, l.most, l.when)
			case l.used+bill > l.most:
				stop.of, stop.shut = l.kind, shut{l.term, int64(l.most)}
				stop.short = "It could cost more than " + strings.Replace(s.name, "Its", "its", 1) + " has left for " + l.when + "."
				stop.message = only + fmt.Sprintf("this request could cost %v. %s has %v of its %v left for %s. %s", bill, startCase(s.who), max(0, l.most-l.used), l.most, l.when, until(now, l.ends))
			default:
				continue
			}
			return stop
		}
	}
	if more := bill - h.bill; more > 0 {
		h.bill = bill
		for _, s := range h.on {
			h.t.of(s.id).Money += more
		}
	}
	return nil
}

// free gives a place back. The gate is locked.
func (h *hold) free() {
	h.t.line = slices.DeleteFunc(h.t.line, func(o *hold) bool { return o == h })
	if !h.in {
		return
	}
	h.in = false
	for _, s := range h.on {
		a := h.t.of(s.id)
		a.load = a.load.plus(load{1, h.size, h.most, h.bill}, -1)
	}
}

// afford asks for room for what a request could cost at the server it has a place at.
func (h *hold) afford(name string, b backend, p *detect.Price, n func() need) *refusal {
	stop := h.pay(name, b, p, n)
	if stop != nil {
		h.t.mu.Lock()
		h.t.unfit(stop)
		h.t.mu.Unlock()
	}
	return stop
}

// drop gives back a place at a server that didn't answer.
func (h *hold) drop() {
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	h.free()
	h.t.admit()
}

// leave gives every place back and counts what was used, in one step: nothing slips in between.
func (h *hold) leave(r Record) {
	h.t.mu.Lock()
	defer h.t.mu.Unlock()
	h.free()
	for _, o := range h.also {
		o.free()
	}
	if r.Limit == "" { // a refusal has been counted
		h.t.count(r)
	}
	h.t.admit()
}

// later says when the day's tokens start again.
func later(now time.Time) string { return until(now, endOf(now)) }

func until(now, ends time.Time) string {
	left := ends.Sub(now).Round(time.Minute)
	in := fmt.Sprintf("%d minutes", max(1, int(left.Minutes())))
	if left >= 2*time.Hour {
		in = fmt.Sprintf("%d hours", int(left.Round(time.Hour).Hours()))
	}
	if left > 48*time.Hour {
		return "It starts again on " + ends.Format("2 January") + "."
	}
	return "It starts again at " + ends.Format("15:04 MST") + ", in " + in + "."
}

func commas(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// What the page shows ---------------------------------------------------------------------------------------------------

// Rule is what something other than a key is held to.
type Rule struct {
	Name string `json:"name"` // as it was called when the rule was made
	Limits
}

// eachKey are the limits of every key that has none of its own.
const eachKey = "each"

// Row is something with limits, or without.
type Row struct {
	ID string `json:"id"` // what to change its limits by
	Rule
	Use Use `json:"use"`
	// Here says that it can be asked now.
	Here bool `json:"here"`
	// Paid says that a model is at a cloud, so it can be limited in dollars. Unpriced: until it has a price, that keeps it from use.
	Paid     bool `json:"paid,omitempty"`
	Unpriced bool `json:"unpriced,omitempty"`
}

// limits shows everything that can have limits, with what it uses.
func (g *Gateway) limits(w http.ResponseWriter, r *http.Request) {
	rules := g.store.Limits()
	use := func(id string) Use { u, _ := g.gate.today(id); return u }
	names, here, paid, unpriced := map[string]string{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for id, name := range g.gate.seen("model") {
		names[id] = name
	}
	for id, rule := range rules {
		names[id] = rule.Name
	}
	for _, m := range g.fleet.view() {
		id := machineScope(m.ID)
		names[id], here[id] = m.Name, m.Online
	}
	for _, b := range g.fleet.backends() {
		id := modelScope(b.model.ID)
		if here[id] = true; names[id] != "" || (b.model.Loaded && !b.cloud()) {
			names[id] = b.model.ID
		}
		if b.cloud() {
			paid[id], unpriced[id] = true, unpriced[id] || g.price(b) == nil
		}
	}
	rows := func(kind string) []Row {
		out := []Row{}
		for id, name := range names {
			if strings.HasPrefix(id, kind+" ") {
				r := Row{ID: id, Rule: Rule{name, rules[id].Limits}, Use: use(id), Here: here[id], Unpriced: unpriced[id]}
				r.Paid = paid[id] || kind == "model" && (r.Money > 0 || r.Month > 0 || r.Use.Month > 0) // or it was, and is out of reach now
				out = append(out, r)
			}
		}
		slices.SortFunc(out, func(a, b Row) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
		return out
	}
	keys := []KeyView{}
	for _, k := range g.store.Keys() {
		keys = append(keys, g.keyView(k))
	}
	_, ends := g.gate.today(everything)
	reply(w, map[string]any{"ends": ends, "all": Row{ID: everything, Rule: rules[everything], Use: use(everything), Here: true}, "each": rules[eachKey].Limits,
		"keys": keys, "machines": rows("machine"), "models": rows("model"), "near": g.tight()})
}

// client is the key a request came with, or what is wrong with it.
func (g *Gateway) client(r *http.Request) (Key, string) {
	k, ok := g.store.Client(keyOf(r))
	switch {
	case !ok && keyOf(r) == "":
		return Key{}, "This gateway needs a client key. Make one on its Clients page, or add a keyless client."
	case !ok:
		return Key{}, "This gateway doesn't know that key. Make one on its Clients page."
	case k.over():
		return Key{}, "This key stopped working on " + k.Until.Local().Format("2 January 2006 at 15:04") + ". It can be given more time on the gateway's Limits page."
	}
	return k, ""
}

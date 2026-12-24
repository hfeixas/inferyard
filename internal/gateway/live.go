package gateway

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"time"
)

func newTraceID() string {
	var id [16]byte
	for id == [16]byte{} {
		rand.Read(id[:])
	}
	return hex.EncodeToString(id[:])
}

// activeRoutes shares the ledger's lock. Its snapshots and the ledger's finished records never change,
// so readers can release the lock before sorting or writing to a slow client.
type activeRoutes map[string]*Record

// The regular request log can contain an upstream error or the name of a coding tool in Auto's explanation.
// Live only needs the outcome and the kind of work, including when reading older logs.
func routeReason(why string) string {
	if prefix, _, named := strings.Cut(why, "coding tool, "); named {
		return prefix + "coding tool"
	}
	return why
}

func forLive(r *Record) *Record {
	why := routeReason(r.Why)
	if why == r.Why && r.Error == "" {
		return r
	}
	safe := *r
	safe.Why = why
	if r.Error != "" {
		safe.Error = http.StatusText(r.Status)
		if r.Status == 499 {
			safe.Error = "The client went away."
		} else if r.Status == 200 || safe.Error == "" {
			safe.Error = "The request failed."
		}
	}
	return &safe
}

func (g *Gateway) routing(r Record) {
	r.Status = 0 // committing a stream doesn't mean it finished
	r.Hops = slices.Clone(r.Hops)
	r.Path = slices.Clone(r.Path)
	snapshot := forLive(&r)
	g.ledger.mu.Lock()
	if g.running == nil {
		g.running = make(activeRoutes)
	}
	g.running[r.TraceID] = snapshot
	g.ledger.mu.Unlock()
	g.events.say("routing", snapshot)
}

func (g *Gateway) forgetRoute(id string) {
	g.ledger.mu.Lock()
	delete(g.running, id)
	g.ledger.mu.Unlock()
}

// Only the serving gateway exports a request. Loading a log or gathering a retiring gateway's last answers
// must not export it again. Repeated refusals still count, but don't fill the log.
func (g *Gateway) completed(r Record, keep bool) {
	if keep {
		g.ledger.finish(r, &g.running)
	} else {
		g.ledger.tallies.add(r)
		g.forgetRoute(r.TraceID)
	}
	if g.telemetry != nil {
		g.telemetry.emit(*forLive(&r))
	}
	g.events.say("request", r)
}

const replayWindow = 30 * time.Minute

func (g *Gateway) live(w http.ResponseWriter, r *http.Request) {
	activeOnly := r.URL.Query().Get("active") == "1"
	l := g.ledger
	l.mu.Lock()
	now := time.Now().UTC()
	active := make([]*Record, 0, len(g.running))
	for _, a := range g.running {
		active = append(active, a)
	}
	requests := []*Record{}
	if !activeOnly {
		since := now.Add(-replayWindow)
		// A request started hours earlier can still overlap this window. Handovers and clock adjustments
		// can also put completions out of time order, so inspect the entire retained tail of the log.
		for i := len(l.all) - 1; i >= 0; i-- {
			x := &l.all[i]
			if x.Status > 0 && !x.At.After(now) && !x.At.Add(time.Duration(x.Ms)*time.Millisecond).Before(since) {
				requests = append(requests, x)
			}
		}
	}
	l.mu.Unlock()
	slices.SortFunc(active, func(a, b *Record) int { return b.At.Compare(a.At) })
	for i, x := range requests {
		requests[i] = forLive(x)
	}
	w.Header().Set("Cache-Control", "no-store")
	reply(w, map[string]any{"now": now, "active": active, "requests": requests})
}

func skipped(b backend) Step {
	s := Step{Skipped: true, Machine: b.name, Place: b.place, Model: b.model.ID, Cloud: b.cloud(), Busy: b.busy}
	if b.server.Load != nil {
		s.Slots = b.server.Load.Slots
	}
	return s
}

// Auto may use another server for a preference, or skip a preference whose concurrency limit is reached.
// Use the actual decision's load, not a fresh look after the request is running.
func (g *Gateway) autoPassed(path []Step, order []backend) []Step {
	to := order[0]
	preferences := g.store.Auto()[to.autoKind]
	picked := to.rank(preferences)
	for _, b := range order[1:] {
		if b.autoKind != to.autoKind || !b.full() || b.key() == to.key() {
			continue
		}
		rank := b.rank(preferences)
		if picked >= 0 && (rank < 0 || rank > picked) {
			continue
		}
		s := skipped(b)
		switch {
		case b.atCapacity():
			s.What = "was passed over. " + b.limit.short
		case rank >= 0 && b.limit == nil && !to.full():
			s.What = "was full"
		default:
			continue
		}
		if !slices.ContainsFunc(path, func(p Step) bool { return p.Machine == s.Machine && p.Model == s.Model }) {
			path = append(path, s)
		}
	}
	return path
}

// Only the exchange's routing loop owns hop indices. A hedge or a retry can append a hop while a prior one
// is still open, so it isn't necessarily the last hop that finishes next.
func (x *exchange) startHop(a *attempt, at time.Time) {
	b := a.b
	h := Hop{Machine: b.name, Place: b.place, Model: b.model.ID, Cloud: b.cloud(), Busy: b.busy, StartMs: int(at.Sub(x.started).Milliseconds())}
	if b.server.Load != nil {
		h.Slots = b.server.Load.Slots
	}
	a.hop = len(x.rec.Hops)
	x.rec.Hops = append(x.rec.Hops, h)
}

func (x *exchange) endHop(a *attempt, at time.Time, status int, what string) {
	h := &x.rec.Hops[a.hop]
	h.EndMs, h.Status, h.What = int(at.Sub(x.started).Milliseconds()), status, what
}

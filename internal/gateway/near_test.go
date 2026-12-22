package gateway

import (
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

// A limit is told of twice at most: when most of it is used, and when nothing or too little is left. Another day is another matter.
func TestALimitIsToldWhenNearAndWhenReached(t *testing.T) {
	t.Parallel()
	dir, clock := t.TempDir(), time.Date(2026, 5, 11, 9, 0, 0, 0, time.Local)
	var g *Gateway
	start := func() {
		var err error
		if g, _, err = New(dir, "test", slog.New(slog.DiscardHandler)); err != nil {
			t.Fatal(err)
		}
		g.gate.now = func() time.Time { return clock }
		for _, r := range g.ledger.all { // which were too old for the real date
			g.gate.remember(r)
		}
	}
	start()
	key, _, err := g.store.AddKey("opencode", Limits{Money: 8 * dollar})
	if err != nil {
		t.Fatal(err)
	}
	g.store.SetLimits(everything, Rule{Limits: Limits{Month: 100 * dollar}})
	to := Tell{URL: "http://x"}
	// heard is what is told in the minute that follows.
	heard := func() string {
		t.Helper()
		var out []string
		for range 3 {
			for _, c := range g.watcher.look(clock, g.signs(to)) {
				out = append(out, c.Kind+" "+c.State+": "+c.Text)
			}
			clock = clock.Add(steadyFor)
		}
		return strings.Join(out, "\n")
	}
	spend := func(m Money) {
		r := Record{At: clock.UTC(), Client: "opencode", Key: key.ID, Status: 200, Model: "m", Machine: "a", Place: "a:1", Cost: m, Priced: true}
		g.ledger.add(r)
		g.gate.remember(r)
	}
	is := func(when, want string) {
		t.Helper()
		if got := heard(); got != want {
			t.Errorf("%s it said\n%s\nand not\n%s", when, got, want)
		}
	}
	is("at first", "")
	spend(6 * dollar)
	is("at three quarters", "")
	spend(dollar / 2)
	is("at four fifths", "limit near: opencode has spent $6.50 of its $8 for today.")
	is("a minute later", "")
	start()
	is("after a restart", "")
	spend(dollar / 2)
	is("a little further", "")
	spend(dollar)
	full := heard()
	if !strings.HasPrefix(full, "limit full: opencode has spent all of its $8 for today. It starts again at ") || strings.Contains(full, "\n") {
		t.Errorf("when all is spent it said %q", full)
	}
	start()
	is("after another restart", "")

	// Whoever raises a limit knows how it stands, but not how it goes on.
	g.store.SetKey(key.ID, "opencode", Limits{Money: 9 * dollar})
	is("with a higher limit", "")
	spend(dollar)
	if full := heard(); !strings.HasPrefix(full, "limit full: opencode has spent all of its $9") {
		t.Errorf("when that is spent too it said %q", full)
	}

	clock = clock.AddDate(0, 0, 1)
	is("the next day", "")
	spend(8 * dollar)
	is("near it on that day", "limit near: opencode has spent $8 of its $9 for today.")
	stop := &refusal{status: 429, kind: "money", on: keyScope(key.ID), quota: true, of: "money", shut: shut{dayOf(clock), int64(9 * dollar)}}
	g.gate.tell(key.ID, stop)
	if full := heard(); !strings.HasPrefix(full, "limit full: opencode has spent $8 of its $9 for today. A request that could have gone past that was refused.") {
		t.Errorf("when a request was refused it said %q", full)
	}
	start() // which forgets the refusal, but not that it was told
	is("after a restart that day", "")
	for range 4 {
		clock = clock.AddDate(0, 0, 1)
		spend(8 * dollar)
		heard()
	}
	clock = clock.AddDate(0, 0, 1)
	g.store.SetKey(key.ID, "opencode", Limits{})
	spend(35 * dollar)
	is("near the month's", "limit near: Everything together has spent $84 of its $100 for this month.")

	// A tool without a limit of its own is held to every tool's.
	g.store.SetLimits(eachKey, Rule{Limits: Limits{Tokens: 1000}})
	heard()
	r := Record{At: clock.UTC(), Client: "opencode", Key: key.ID, Status: 200, Model: "m", Machine: "a", Place: "a:1", In: 900}
	g.ledger.add(r)
	g.gate.remember(r)
	is("near every tool's", "limit near: opencode has used 900 of its 1,000 tokens for today.")

	// A key that ends.
	y, m, d := clock.Date()
	g.store.SetKey(key.ID, "opencode", Limits{Until: time.Date(y, m, d+6, 0, 0, 0, 0, time.Local)})
	is("a week before a key ends", "")
	clock = clock.AddDate(0, 0, 3)
	is("in its last days", "key near: The key opencode stops working after Friday 22 May.")
	is("and then", "")
	clock = clock.AddDate(0, 0, 3)
	is("afterwards", "key full: The key opencode has stopped working. Its last day was Friday 22 May.")

	// Who doesn't want to hear of limits doesn't.
	to.NoLimits = true
	for id := range g.signs(to) {
		t.Errorf("%s is still watched", id)
	}
}

// Requests that run may hold the rest of a limit for a moment. That is neither news nor a reason to come back tomorrow.
func TestRoomThatOthersHoldIsFreeSoon(t *testing.T) {
	t.Parallel()
	g := newGate()
	price := &detect.Price{Rates: detect.Rates{Written: 1000}}
	for _, l := range []Limits{{Money: 10 * dollar}, {Month: 10 * dollar}, {Cloud: new(10_000)}} {
		on := []scope{{id: fmt.Sprint("key ", l.Money, l.Month), Limits: l, who: "this key", name: "Its key"}}
		ask := func(tokens int) *refusal {
			n := func() need { return need{answer: tokens} }
			h := g.queue(on, n)
			if l.Cloud != nil {
				return h.cloud("m", n)
			}
			return h.pay("m", backend{}, price, n)
		}
		const size = 6000 // or $6
		if stop := ask(size); stop != nil {
			t.Fatalf("the first of %+v is refused: %+v", l, stop)
		}
		if stop := ask(size); stop == nil || stop.quota || stop.of != "" || stop.again > time.Minute || !strings.Contains(stop.message, "running") {
			t.Errorf("one that must wait for another under %+v gets %+v", l, stop)
		}
		if stop := ask(3 * size); stop == nil || !stop.quota || stop.of == "" || stop.again < time.Minute && time.Until(endOf(time.Now())) > time.Hour {
			t.Errorf("one that can never fit under %+v gets %+v", l, stop)
		}
	}
}

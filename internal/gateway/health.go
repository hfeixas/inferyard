package gateway

import (
	"bytes"
	"context"
	"encoding/json"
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

// health is what real requests show of each model at each server. One that fails is rested: requests go elsewhere while
// anything else can answer, and it is tried again by itself.
//
// Being stuck can't be read from an engine's counters: while it reads a long prompt, none of them move. So a server that
// is silent for far longer than its prompt should take only loses new requests. The one waiting there is never cut off;
// another server is asked beside it, and the first to answer wins.
type health struct {
	mu    sync.Mutex
	pulse map[string]*pulse
	heard map[string]time.Time // when each place last did anything

	first, most time.Duration // how long a rest is, doubling from one to the other
	patience    time.Duration // the least silence that is odd
}

type pulse struct {
	faults int // in a row
	until  time.Time
	why    string
	waking bool
}

// faultsToRest is how many errors in a row rest a server that did answer: one may be the request's own fault.
const faultsToRest = 3

func newHealth() *health {
	return &health{pulse: map[string]*pulse{}, heard: map[string]time.Time{}, first: 5 * time.Second, most: 2 * time.Minute, patience: 3 * time.Minute}
}

func (b backend) key() string { return b.place + " " + b.model.ID }

// resting says why a model at a place is being left alone; "" when it isn't.
func (h *health) resting(key string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p := h.pulse[key]; p != nil && (p.waking || time.Now().Before(p.until)) {
		return p.why
	}
	return ""
}

func (h *health) hear(place string) {
	h.mu.Lock()
	h.heard[place] = time.Now()
	h.mu.Unlock()
}

// silence is how long a place has done nothing, counted from since at the earliest.
func (h *health) silence(place string, since time.Time) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	if at := h.heard[place]; at.After(since) {
		since = at
	}
	return time.Since(since)
}

// good: it answered. It reports whether that ends a rest.
func (h *health) good(key string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.pulse[key]
	delete(h.pulse, key)
	return p != nil && !p.until.IsZero()
}

// bad: it failed. sure is for a failure that can't be the request's own fault. It reports whether a rest begins that
// somebody must end.
func (h *health) bad(key, why string, sure bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.pulse[key]
	if p == nil {
		p = &pulse{}
		h.pulse[key] = p
	}
	p.faults++
	p.why = why
	if sure && p.faults < faultsToRest {
		p.faults = faultsToRest
	}
	if p.faults < faultsToRest {
		return false
	}
	p.until = time.Now().Add(min(h.first<<min(p.faults-faultsToRest, 10), h.most))
	begins := !p.waking
	p.waking = true
	return begins
}

// clear forgets what went wrong at a place.
func (h *health) clear(place string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	maps.DeleteFunc(h.pulse, func(key string, _ *pulse) bool { return strings.HasPrefix(key, place+" ") })
}

// pause leaves a server alone for as long as it asked.
func (h *health) pause(key, why string, d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p := h.pulse[key]; p == nil || !p.waking {
		h.pulse[key] = &pulse{until: time.Now().Add(d), why: why}
	}
}

// rest leaves a model alone and wakes it when it answers again.
func (g *Gateway) rest(b backend, why string, sure bool) {
	if g.health.bad(b.key(), why, sure) {
		g.log.Warn("resting a server", "model", b.model.ID, "machine", b.name, "why", why)
		g.fleet.changed()
		go g.wake(b.place, b.model.ID)
	}
}

// wake tests a resting model with a request of its own, so that no one's work is the test. It asks nothing while the
// server is busy, and never what costs money or would load a model: there, the next request is the test.
func (g *Gateway) wake(place, model string) {
	key := place + " " + model
	for {
		g.health.mu.Lock()
		p := g.health.pulse[key]
		if p == nil { // it answered someone
			g.health.mu.Unlock()
			return
		}
		wait, why := time.Until(p.until), p.why
		g.health.mu.Unlock()
		if wait > 0 {
			time.Sleep(wait)
			continue
		}
		all := g.fleet.backends()
		i := slices.IndexFunc(all, func(b backend) bool { return b.key() == key })
		if i < 0 { // gone, or its agent saw it fail and tests it before offering it again
			g.health.good(key)
			g.fleet.changed()
			return
		}
		b := all[i]
		if b.server.Cloud || !b.model.Loaded || b.model.Kind != "chat" {
			g.health.mu.Lock()
			p.waking, p.faults = false, faultsToRest-1
			g.health.mu.Unlock()
			g.fleet.changed()
			return
		}
		if b.busy > 0 {
			g.health.mu.Lock()
			p.until = time.Now().Add(g.health.first)
			g.health.mu.Unlock()
			continue
		}
		if err := g.test(b); err != nil {
			g.health.bad(key, why, true)
			continue
		}
		g.health.good(key)
		g.log.Info("a server answers again", "model", model, "machine", b.name)
		g.fleet.changed()
		return
	}
}

// test asks a model for one word.
func (g *Gateway) test(b backend) error {
	path := jobs["chat"].paths[0]
	if !b.has("chat") {
		path = jobs["messages"].paths[0]
	}
	body, _ := json.Marshal(map[string]any{"model": b.model.ID, "max_tokens": 1, "messages": []any{map[string]string{"role": "user", "content": "Hi"}}})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("http://machine/s/%d%s", b.port, path), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Anthropic-Version", "2023-06-01")
	g.fleet.fly(b.place, 1)
	defer g.fleet.fly(b.place, -1)
	res, err := b.transport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != 200 {
		return fmt.Errorf("it answered %d", res.StatusCode)
	}
	return nil
}

// patienceFor is how long a server may be silent over a prompt of this size before that is odd: four times what reading
// it should take, by what this model has shown, or by a slow machine's pace when it has shown nothing.
func (g *Gateway) patienceFor(b backend, size int) time.Duration {
	tokens := float64(size) / 3
	if b.model.Context > 0 {
		tokens = min(tokens, float64(b.model.Context))
	}
	pace := g.ledger.speed(b.place, b.model.ID).Read
	if pace == 0 {
		pace = 100
	}
	d := time.Duration(4 * tokens / pace * float64(time.Second))
	if !b.model.Loaded {
		d += 5 * time.Minute
	}
	return max(d, g.health.patience)
}

// asked is how long a server that is too busy wants to be left alone.
func asked(h http.Header) time.Duration {
	n, err := strconv.Atoi(h.Get("Retry-After"))
	if err != nil || n < 1 {
		return 5 * time.Second
	}
	return min(time.Duration(n)*time.Second, time.Minute)
}

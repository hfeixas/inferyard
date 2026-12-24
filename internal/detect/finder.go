package detect

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Finder looks for inference servers again and again. It remembers what it saw, so that a look costs next to nothing
// while nothing changes, and so that programs which aren't model servers are left in peace.
type Finder struct {
	ports ports
	mu    sync.Mutex
	at    map[int]*place
}

// place is a port something listens on, and what is known of it.
type place struct {
	Listener
	since  time.Time // when it was first seen
	next   time.Time // when to ask it again what it is
	wide   time.Time // when to try the addresses that few engines use
	asking bool
	server *Server // nil when it isn't an inference server, as far as is known. Never changed, only replaced.
	mute   bool    // it was one, and it listens but doesn't answer
}

// Options for a look around.
type Options struct {
	// Keys by port, for servers that want one. They are used on this machine and never leave it.
	Keys map[int]string
	// Skip these ports: our own.
	Skip map[int]bool
	// Wait is how long to wait for slow answers, which the next look then has. Zero waits for them all.
	Wait time.Duration
}

const (
	lookAgain = time.Minute      // how often a server is asked again what it is and which models it has
	lookSoon  = 15 * time.Second // and one that loads and drops models as it runs
	seldom    = 5 * time.Minute  // how often, at last, a web server that isn't one
	hardly    = time.Hour        // and a program that isn't even that
)

// Find returns the inference servers running on this machine.
func (f *Finder) Find(ctx context.Context, o Options) ([]Server, error) {
	all, err := f.ports.look(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing the ports in use: %w", err)
	}
	now, here, was := time.Now(), map[int]*place{}, f.at
	gate, done := make(chan struct{}, 32), make(chan struct{})
	var wg sync.WaitGroup
	f.mu.Lock()
	for _, l := range onePerPort(all) {
		if o.Skip[l.Port] {
			continue
		}
		p := was[l.Port]
		if p == nil || p.ID != l.ID || (l.ID == 0 && p.PID != l.PID) { // new, or closed and opened again since
			p = &place{since: now}
		}
		p.Listener, here[l.Port] = l, p
		if p.asking || (p.server == nil && now.Before(p.next)) {
			continue
		}
		p.asking = true
		whole := !now.Before(p.next)
		if l.briefly = p.server == nil && now.Before(p.wide); whole && !l.briefly {
			p.wide = now.Add(seldom)
		}
		wg.Go(func() {
			gate <- struct{}{}
			defer func() { <-gate }()
			if whole {
				f.ask(ctx, p, l, o.Keys[l.Port])
			} else {
				f.refresh(ctx, p)
			}
		})
	}
	f.at = here
	f.mu.Unlock()
	go func() { wg.Wait(); close(done) }()
	var late <-chan time.Time
	if o.Wait > 0 {
		late = time.After(o.Wait)
	}
	select {
	case <-done:
	case <-late:
	}
	return f.servers(), nil
}

func (f *Finder) servers() []Server {
	f.mu.Lock()
	defer f.mu.Unlock()
	var found []Server
	for _, p := range f.at {
		if p.server == nil {
			continue
		}
		s := *p.server
		if p.mute { // as it was when it last answered, with no room for more
			slots := 1
			if s.Load != nil {
				slots = max(1, s.Load.Slots)
			}
			s.mute, s.Load = true, &Load{Slots: slots, Running: slots}
		}
		found = append(found, s)
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Port < found[j].Port })
	markFronts(found)
	return found
}

// ask finds out what is on a port, and decides when to ask again.
func (f *Finder) ask(ctx context.Context, p *place, l Listener, key string) {
	var shows map[string]ollamaInfo
	if p.server != nil {
		shows = p.server.shows
	}
	s, ok := look(ctx, l, key, shows)
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	p.asking = false
	switch {
	case ok:
		p.server, p.mute = &s, false
		if s.State != Loading { // or at each look, so that it is offered as soon as it is ready
			p.next = now.Add(lookAgain)
			if e := known(s.Engine); e != nil && e.shelf {
				p.next = now.Add(lookSoon)
			}
		}
	case s.mute && p.server != nil:
		p.mute = true
	default:
		if p.server != nil {
			p.server, p.mute, p.since = nil, false, now
		}
		p.next = now.Add(leave(s, now.Sub(p.since)))
	}
}

// leave is how long to leave a program alone that didn't answer like an inference server, by how long it has been there.
func leave(s Server, age time.Duration) time.Duration {
	const atLeast = 3 * time.Second
	switch {
	case s.own: // an engine that isn't ready yet
		return 0
	case s.status >= 500 && age < 15*time.Minute: // it may be a server still loading its model
		return 6 * time.Second
	case s.status > 0: // a web site
		return max(atLeast, min(age/2, seldom))
	default: // no web server. Some never let go of a connection that said nothing they know, so each one costs them.
		return max(atLeast, min(age, hardly))
	}
}

// refresh sees how busy a server is.
func (f *Finder) refresh(ctx context.Context, p *place) {
	s := *p.server
	answers := Refresh(ctx, &s)
	f.mu.Lock()
	defer f.mu.Unlock()
	p.asking = false
	p.server = &s
	if !answers {
		p.next = time.Time{} // the next look finds out more
	}
}

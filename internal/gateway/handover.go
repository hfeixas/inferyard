package gateway

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A gateway that is replaced finishes the answers it is writing while the next one already works, in the same folder. From
// then on the folder is the next one's. What the old one still has to say of its last requests it leaves there as small
// files, which the next one counts as its own. Another file says what those still running may come to, for the limits.

// retire hands over, and until ctx ends gives back connections to the machines as they come free. The channel it returns is
// closed when nothing more is written.
func (g *Gateway) retire(ctx context.Context) <-chan struct{} {
	if err := g.store.Flush(); err != nil {
		g.log.Warn("the settings can't be flushed on shutdown", "err", err)
	}
	if err := g.fleet.remember(); err != nil {
		g.log.Warn("the machines can't be written down for the next start", "err", err)
	}
	g.fleet.writing.Lock()
	g.fleet.retired = true
	g.fleet.writing.Unlock()
	g.ledger.writeMu.Lock()
	g.ledger.mu.Lock()
	g.ledger.retired = true
	g.ledger.mu.Unlock()
	g.ledger.writeMu.Unlock()
	g.gate.elsewhere(nil) // an even older one is the next one's to follow
	began := time.Now()
	g.giveBack(began)
	still := stillRuns{path: filepath.Join(lateIn(g.ledger.dir), rand.Text()+running)}
	still.say(g.gate.runs())
	if g.Left != nil {
		g.Left()
	}
	over := make(chan struct{})
	go func() {
		defer close(over)
		for tick := time.NewTicker(200 * time.Millisecond); ; {
			select {
			case <-ctx.Done():
				tick.Stop()
				still.say(nil)
				return
			case <-tick.C:
				g.giveBack(began)
				still.say(g.gate.runs())
			}
		}
	}()
	return over
}

const (
	running   = ".running"      // how the file is called that says what still runs at a gateway that was replaced
	goneQuiet = 5 * time.Second // without a word for so long, it has crashed
)

// stillRuns is that file, from the side that writes it. It is written again every second, as a sign of life.
type stillRuns struct {
	path string
	said map[string]load
	at   time.Time
}

func (s *stillRuns) say(now map[string]load) {
	if len(now) == 0 {
		if len(s.said) > 0 {
			os.Remove(s.path)
		}
		s.said = nil
		return
	}
	if maps.Equal(now, s.said) && time.Since(s.at) < time.Second {
		return
	}
	data, _ := json.Marshal(now)
	if os.MkdirAll(filepath.Dir(s.path), 0o700) == nil && replace(s.path, data) == nil {
		s.said, s.at = now, time.Now()
	}
}

// giveBack lets go of each machine's spare connections, but for two while a request here still waits for its turn, or may
// still be on its way in.
func (g *Gateway) giveBack(began time.Time) {
	g.fleet.mu.RLock()
	defer g.fleet.mu.RUnlock()
	busy := 0
	for _, m := range g.fleet.machines {
		if m.pool != nil {
			m.transport.CloseIdleConnections()
			busy += m.pool.Busy()
		}
	}
	but := 0
	if int(g.asking.Load()) > busy || time.Since(began) < unsaid {
		but = 2
	}
	for _, m := range g.fleet.machines {
		if m.pool != nil {
			m.pool.Retire(but)
		}
	}
}

func lateIn(dir string) string { return filepath.Join(dir, "late") }

// leave writes down a request that ended here after the next gateway had started. The caller holds the lock.
func (l *ledger) leave(line []byte) error {
	dir := lateIn(l.dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return replace(filepath.Join(dir, rand.Text()+".json"), line)
}

// gather counts the requests that an earlier gateway finished since, and holds back what it still runs. That is read first:
// a request that ends in between counts twice for a moment, and never not at all.
func (g *Gateway) gather() {
	dir := lateIn(g.ledger.dir)
	files, _ := os.ReadDir(dir)
	still := map[string]load{}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), running) {
			continue
		}
		path := filepath.Join(dir, f.Name())
		if at, err := f.Info(); err != nil || time.Since(at.ModTime()) > goneQuiet {
			os.Remove(path)
			continue
		}
		var one map[string]load
		if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &one) == nil {
			for id, l := range one {
				still[id] = still[id].plus(l, 1)
			}
		}
	}
	files, _ = os.ReadDir(dir)
	defer g.gate.elsewhere(still)
	for _, f := range files {
		path := filepath.Join(dir, f.Name())
		if !strings.HasSuffix(path, ".json") {
			continue
		}
		data, err := os.ReadFile(path)
		var r Record
		if err != nil || json.Unmarshal(data, &r) != nil {
			continue
		}
		if os.Remove(path) != nil { // or it would be counted again and again
			continue
		}
		g.ledger.add(r)
		g.gate.remember(r)
		g.talks.remember(r)
		g.again.remember(r)
		g.events.say("request", r)
	}
}

func (g *Gateway) gatherOn(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			g.gather()
		}
	}
}

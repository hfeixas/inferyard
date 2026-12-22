package gateway

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A gateway that is replaced finishes the answers it is writing while the next one already works, in the same folder. From
// then on the folder is the next one's. What the old one still has to say of its last requests it leaves there as small
// files, which the next one counts as its own.

// retire hands over, and until ctx ends gives back connections to the machines as they come free.
func (g *Gateway) retire(ctx context.Context) {
	if err := g.fleet.remember(); err != nil {
		g.log.Warn("the machines can't be written down for the next start", "err", err)
	}
	g.fleet.writing.Lock()
	g.fleet.retired = true
	g.fleet.writing.Unlock()
	g.ledger.mu.Lock()
	g.ledger.retired = true
	g.ledger.mu.Unlock()
	g.giveBack()
	if g.Left != nil {
		g.Left()
	}
	go func() {
		for tick := time.NewTicker(200 * time.Millisecond); ; {
			select {
			case <-ctx.Done():
				tick.Stop()
				return
			case <-tick.C:
				g.giveBack()
			}
		}
	}()
}

// giveBack lets go of each machine's spare connections, but for two while a request here still waits for its turn.
func (g *Gateway) giveBack() {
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
	if int(g.asking.Load()) > busy {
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

// gather counts the requests that an earlier gateway finished since.
func (g *Gateway) gather() {
	dir := lateIn(g.ledger.dir)
	files, _ := os.ReadDir(dir)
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

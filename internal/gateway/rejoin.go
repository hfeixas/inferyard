package gateway

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

// A gateway that restarts has none of its machines for a few seconds. It remembers which it had and what ran there, so that a
// request can wait for the one it needs instead of being refused, or sent to a second choice that may cost money.

// lastSeen is what is kept of a machine for after a restart.
type lastSeen struct {
	// Seen is when it last reported. Missing: it was here when this was written.
	Seen    time.Time       `json:"seen,omitzero"`
	Servers []detect.Server `json:"servers"`
}

// recall reads what an earlier run kept. Those machines that were here have until due to come back.
func (f *fleet) recall(dir string) {
	f.path, f.due = filepath.Join(dir, "machines.json"), time.Now().Add(goneAfter)
	var kept map[string]lastSeen
	if data, err := os.ReadFile(f.path); err != nil || json.Unmarshal(data, &kept) != nil {
		return
	}
	for id, was := range kept {
		if m := f.machines[id]; m != nil { // or it has been removed since
			m.Servers, m.last, m.due = was.Servers, was.Seen, was.Seen.IsZero()
		}
	}
}

// remember writes down the machines and what runs there, when that has changed.
func (f *fleet) remember() error {
	if f.path == "" {
		return nil
	}
	kept, now := map[string]lastSeen{}, []string{}
	f.mu.RLock()
	for id, m := range f.machines {
		if m.door != nil {
			continue // kept with its key
		}
		was := lastSeen{Servers: m.Servers}
		if m.away() && !f.expected(m) {
			was.Seen = m.lastSeen()
		}
		kept[id] = was
		now = append(now, id+" "+strconv.FormatInt(was.Seen.Unix(), 10)+"\n"+shape(m.Servers))
	}
	f.mu.RUnlock()
	slices.Sort(now)
	sorted := strings.Join(now, "\n")
	f.writing.Lock()
	defer f.writing.Unlock()
	if sorted == f.written || f.retired {
		return nil
	}
	data, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	if err := replace(f.path, data); err != nil {
		return err
	}
	f.written = sorted
	return nil
}

// leave ends the tunnels, so that every machine knows at once that this gateway has stopped.
func (f *fleet) leave() {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for _, m := range f.machines {
		if m.pool != nil {
			m.pool.Close()
		}
	}
}

// expected says whether a machine was here before the restart and still has time to come back. The caller holds the lock.
func (f *fleet) expected(m *machine) bool {
	return m.due && m.pool == nil && time.Now().Before(f.due)
}

// lastSeen is when a machine last reported, to this run of the gateway or to one before it.
func (m *machine) lastSeen() time.Time {
	if m.seen.IsZero() {
		return m.last
	}
	return m.seen
}

// await holds a request for name while a better choice for it than any that is here is on its way back. With no name it waits for
// every machine.
func (f *fleet) await(ctx context.Context, name string) {
	for time.Now().Before(f.due) {
		f.mu.RLock()
		back := f.back
		f.mu.RUnlock()
		if !f.awaited(name) {
			return
		}
		late := time.NewTimer(time.Until(f.due))
		select {
		case <-back:
		case <-late.C:
		case <-ctx.Done():
		}
		late.Stop()
		if ctx.Err() != nil {
			return
		}
	}
}

func (f *fleet) awaited(name string) bool {
	all, wanted := f.backends(), []string{name}
	if a, ok := aliasFor(f.store.Aliases(), name); ok && (a.Name == name || len(serving(all, name)) == 0) {
		wanted = a.Targets
	}
	for _, w := range wanted {
		_, auto := autoKind(w)
		if !auto && len(serving(all, w)) > 0 {
			return false // one as good is here
		}
		if f.returning(w, auto || name == "") {
			return true
		}
	}
	return false
}

// returning says whether a machine on its way back serves a model, or any at all.
func (f *fleet) returning(model string, any bool) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for id, m := range f.machines {
		if !f.expected(m) {
			continue
		}
		for _, s := range m.Servers {
			if s.State != detect.Ready || s.Front != 0 || !f.store.shared(place(id, s.Port), !s.Cloud) {
				continue
			}
			for _, x := range s.Models {
				if any && !s.Cloud || strings.EqualFold(x.ID, model) || strings.EqualFold(m.Name+"/"+x.ID, model) {
					return true
				}
			}
		}
	}
	return false
}

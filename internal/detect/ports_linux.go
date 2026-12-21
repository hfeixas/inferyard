package detect

import (
	"context"
	"os"
	"time"
)

// ports lists what listens on this machine. The kernel's table of sockets says at once whether anything changed; which
// process has each is only looked up when something did, and now and then.
type ports struct {
	table  uint64
	since  time.Time // when the table last changed
	walked time.Time
	last   []Listener
}

func (p *ports) look(context.Context) ([]Listener, error) {
	table, err := uint64(0), error(nil)
	for _, name := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, e := os.ReadFile(name)
		if e != nil {
			err = e // a machine without IPv6 has only the first
			continue
		}
		for _, l := range parseProcNet(data) {
			table += (l.ID + 1) * uint64(l.Port) * 0x9e3779b97f4a7c15 // in any order
		}
	}
	now := time.Now()
	if table != p.table {
		p.table, p.since = table, now
	}
	// A container's port opens before the engine inside it runs, so the owner is looked up for a while after a change.
	if p.walked.IsZero() || now.Sub(p.since) < time.Minute || now.Sub(p.walked) > 30*time.Second {
		p.last, p.walked = linuxListeners("/proc"), now
	}
	if len(p.last) > 0 {
		err = nil
	}
	return append([]Listener(nil), p.last...), err
}

// connections lists the ports a process is connected to.
func connections(pid int) []int { return linuxConnections("/proc", pid) }

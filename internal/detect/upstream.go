package detect

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Own says whether the server's process is an engine itself, and not something that only passes requests on.
func (s Server) Own() bool { return s.own }

// InGroup matches the kernel's listener owner, not a claimed engine or port.
func (s Server) InGroup(group int) bool {
	if s.pid <= 0 || group <= 0 {
		return false
	}
	id, err := syscall.Getpgid(s.pid)
	return err == nil && id == group
}

// Behind watches where a server's process connects to on this machine until ctx ends, and returns the first of ports it
// was seen talking to: the engine that really answers. A proxy may go by any model's name, whatever is behind it.
func (s Server) Behind(ctx context.Context, ports map[int]bool) int {
	for s.pid != 0 && ctx.Err() == nil {
		for _, p := range connections(s.pid) {
			if p != s.Port && ports[p] {
				return p
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}
	return 0
}

func linuxConnections(proc string, pid int) []int {
	open := map[string]int{} // socket inode -> the port at the other end
	for _, name := range []string{"tcp", "tcp6"} {
		data, _ := os.ReadFile(filepath.Join(proc, "net", name))
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line)
			if len(f) < 10 || f[3] != "01" { // 01: established
				continue
			}
			_, port, _ := strings.Cut(f[2], ":")
			if p, err := strconv.ParseInt(port, 16, 32); err == nil {
				open[f[9]] = int(p)
			}
		}
	}
	dir := filepath.Join(proc, strconv.Itoa(pid), "fd")
	links, _ := os.ReadDir(dir)
	var ports []int
	for _, l := range links {
		to, _ := os.Readlink(filepath.Join(dir, l.Name()))
		if p, ok := open[strings.TrimSuffix(strings.TrimPrefix(to, "socket:["), "]")]; ok {
			ports = append(ports, p)
		}
	}
	return ports
}

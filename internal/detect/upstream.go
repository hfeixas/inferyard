package detect

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Own says whether the server's process is an engine itself, and not something that only passes requests on.
func (s Server) Own() bool { return s.own }

// Behind watches where a server's process connects to on this machine until ctx ends, and returns the first of ports it
// was seen talking to: the engine that really answers. A proxy may go by any model's name, whatever is behind it.
func (s Server) Behind(ctx context.Context, ports map[int]bool) int {
	for s.pid != 0 && ctx.Err() == nil {
		for _, p := range connections(ctx, s.pid) {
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

// connections lists the ports a process is connected to.
func connections(ctx context.Context, pid int) []int {
	if runtime.GOOS == "linux" {
		return linuxConnections("/proc", pid)
	}
	out, _ := exec.CommandContext(ctx, "lsof", "-nP", "-a", "-p", strconv.Itoa(pid), "-iTCP", "-sTCP:ESTABLISHED", "-Fn").Output()
	var ports []int
	for _, line := range strings.Split(string(out), "\n") {
		if _, to, ok := strings.Cut(line, "->"); ok {
			if p, err := strconv.Atoi(to[strings.LastIndexByte(to, ':')+1:]); err == nil {
				ports = append(ports, p)
			}
		}
	}
	return ports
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

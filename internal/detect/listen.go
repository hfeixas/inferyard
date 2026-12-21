// Package detect finds the inference servers already running on this machine and says what each one is, which models it
// serves and how busy it is. It only reads: it never starts, stops or configures an engine.
package detect

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Listener is a TCP port something on this machine listens on.
type Listener struct {
	Port int
	// Host is the address to reach it at from here: loopback when it listens on every address.
	Host string
	// Bind is what it listens on: "*" for every address.
	Bind string
	PID  int
	// Exe and Args are the owning process's, when this user may see them. They stay on this machine.
	Exe  string
	Args []string
}

// notModels are ports that are never a model server's.
var notModels = map[int]bool{22: true, 25: true, 53: true, 111: true, 139: true, 445: true, 631: true, 3306: true, 5353: true, 5432: true, 6379: true, 11211: true, 27017: true}

// Listeners lists the ports this machine listens on, one entry a port.
func Listeners(ctx context.Context) ([]Listener, error) {
	var found []Listener
	var err error
	if runtime.GOOS == "linux" {
		found = linuxListeners("/proc")
	} else {
		found, err = lsofListeners(ctx)
	}
	return onePerPort(found), err
}

// onePerPort keeps the best address of each port: loopback over a named address, so a server on both is asked at home.
func onePerPort(all []Listener) []Listener {
	best := map[int]Listener{}
	rank := func(l Listener) int {
		ip, err := netip.ParseAddr(l.Host)
		switch {
		case l.Host == "127.0.0.1":
			return 0
		case err == nil && ip.Is4():
			return 1
		default:
			return 2
		}
	}
	for _, l := range all {
		if l.Port < 1024 || notModels[l.Port] {
			continue
		}
		if have, ok := best[l.Port]; !ok || rank(l) < rank(have) {
			best[l.Port] = l
		}
	}
	out := make([]Listener, 0, len(best))
	for _, l := range best {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}

func reach(bind string) string {
	switch bind {
	case "*", "0.0.0.0", "::", "":
		return "127.0.0.1"
	}
	return bind
}

func lsofListeners(ctx context.Context) ([]Listener, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fpn").Output()
	found := parseLsof(out)
	if len(found) > 0 {
		err = nil // lsof exits 1 when it could not see everything
	}
	pids := map[int]bool{}
	for _, l := range found {
		pids[l.PID] = true
	}
	commands := psCommands(ctx, pids)
	for i := range found {
		if args := commands[found[i].PID]; len(args) > 0 {
			found[i].Exe, found[i].Args = args[0], args[1:]
		}
	}
	return found, err
}

func parseLsof(out []byte) []Listener {
	var found []Listener
	pid := 0
	for _, line := range strings.Split(string(out), "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(line[1:])
		case 'n':
			at := strings.LastIndexByte(line, ':')
			if at < 1 {
				continue
			}
			port, err := strconv.Atoi(line[at+1:])
			if err != nil {
				continue
			}
			bind := strings.Trim(line[1:at], "[]")
			found = append(found, Listener{Port: port, Host: reach(bind), Bind: bind, PID: pid})
		}
	}
	return found
}

func psCommands(ctx context.Context, pids map[int]bool) map[int][]string {
	if len(pids) == 0 {
		return nil
	}
	ids := make([]string, 0, len(pids))
	for pid := range pids {
		ids = append(ids, strconv.Itoa(pid))
	}
	out, _ := exec.CommandContext(ctx, "ps", "-ww", "-o", "pid=,command=", "-p", strings.Join(ids, ",")).Output()
	commands := map[int][]string{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if pid, err := strconv.Atoi(f[0]); err == nil {
			commands[pid] = f[1:]
		}
	}
	return commands
}

func linuxListeners(proc string) []Listener {
	var found []Listener
	inodes := map[string]int{} // socket inode -> index in found
	for _, name := range []string{"tcp", "tcp6"} {
		data, err := os.ReadFile(filepath.Join(proc, "net", name))
		if err != nil {
			continue
		}
		for _, l := range parseProcNet(data) {
			inodes[l.inode] = len(found)
			found = append(found, l.Listener)
		}
	}
	dirs, _ := filepath.Glob(filepath.Join(proc, "[0-9]*"))
	for _, dir := range dirs {
		pid, err := strconv.Atoi(filepath.Base(dir))
		if err != nil {
			continue
		}
		links, err := os.ReadDir(filepath.Join(dir, "fd"))
		if err != nil {
			continue // another user's process
		}
		for _, link := range links {
			to, err := os.Readlink(filepath.Join(dir, "fd", link.Name()))
			if err != nil || !strings.HasPrefix(to, "socket:[") {
				continue
			}
			at, ok := inodes[strings.TrimSuffix(strings.TrimPrefix(to, "socket:["), "]")]
			if !ok || found[at].PID != 0 {
				continue
			}
			found[at].PID = pid
			raw, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
			if args := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00"); len(args) > 0 && args[0] != "" {
				found[at].Exe, found[at].Args = args[0], args[1:]
			}
		}
	}
	return found
}

type procListener struct {
	Listener
	inode string
}

func parseProcNet(data []byte) []procListener {
	var found []procListener
	lines := bufio.NewScanner(bytes.NewReader(data))
	for lines.Scan() {
		f := strings.Fields(lines.Text())
		if len(f) < 10 || f[3] != "0A" { // 0A: listening
			continue
		}
		hexIP, hexPort, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		port, err := strconv.ParseInt(hexPort, 16, 32)
		if err != nil {
			continue
		}
		raw, err := hex.DecodeString(hexIP)
		if err != nil || len(raw)%4 != 0 {
			continue
		}
		for i := 0; i < len(raw); i += 4 { // each 32-bit word is little-endian
			raw[i], raw[i+1], raw[i+2], raw[i+3] = raw[i+3], raw[i+2], raw[i+1], raw[i]
		}
		bind := net.IP(raw).String()
		found = append(found, procListener{Listener{Port: int(port), Host: reach(bind), Bind: bind}, f[9]})
	}
	return found
}

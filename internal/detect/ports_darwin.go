package detect

import (
	"bytes"
	"context"
	"encoding/binary"
	"slices"
	"syscall"
	"unsafe"
)

// ports lists what listens on this machine, by asking the kernel about each process. lsof does the same in a process of
// its own, for all of them each time: a tenth of a second of work, where this takes a few milliseconds.
type ports struct {
	of    map[uint32]files
	args  map[int][]string // the command lines of the processes that listen
	looks uint32
}

// files is what a process had open the last time it was looked at.
type files struct {
	list  []byte   // each file's number and kind, in order
	watch []uint32 // the TCP sockets in use, in order. That one listens now, or is another under the same number, isn't in the list
	open  []Listener
}

// afresh is how many looks may pass before a process is asked for every socket again, seen before or not.
const afresh = 5

func (p *ports) look(ctx context.Context) ([]Listener, error) {
	pids, ok := procInfo(1, 1, 0, 0, make([]byte, 16<<10)) // every process
	if !ok {
		return lsofListeners(ctx)
	}
	p.looks++
	buf, one := make([]byte, 16<<10), make([]byte, 1024)
	now, found := make(map[uint32]files, len(p.of)), []Listener(nil)
	for ; len(pids) >= 4; pids = pids[4:] {
		pid := binary.LittleEndian.Uint32(pids)
		list, ok := procInfo(2, uintptr(pid), 1, 0, buf) // the files it has open
		if !ok {
			continue // another user's, or gone
		}
		buf = list[:cap(list)]
		f := p.of[pid]
		if (pid+p.looks)%afresh == 0 { // some at each look
			f = files{}
		}
		if len(f.watch) > 0 || !bytes.Equal(f.list, list) {
			was := f
			f = files{list: was.list}
			if !bytes.Equal(was.list, list) {
				f.list = bytes.Clone(list)
			}
			for _, s := range sockets(pid, news(was, list), one) {
				if s.over() { // a program that never closes these can have thousands
					continue
				}
				f.watch = append(f.watch, s.file)
				if s.state == listening {
					s.PID = int(pid)
					f.open = append(f.open, s.Listener)
				}
			}
		}
		now[pid] = f
		found = append(found, f.open...)
	}
	p.of = now
	if len(found) == 0 {
		return lsofListeners(ctx)
	}
	p.name(ctx, found)
	return found, nil
}

// news leaves of a list of files those that weren't in it before, and those to watch.
func news(was files, list []byte) []byte {
	out, old := []byte(nil), was.list
	for ; len(list) >= 8; list = list[8:] {
		file := binary.LittleEndian.Uint32(list)
		for len(old) >= 8 && binary.LittleEndian.Uint32(old) < file {
			old = old[8:]
		}
		if len(old) < 8 || !bytes.Equal(old[:8], list[:8]) || watched(was.watch, file) {
			out = append(out, list[:8]...)
		}
	}
	return out
}

func watched(files []uint32, file uint32) bool {
	_, yes := slices.BinarySearch(files, file)
	return yes
}

// name fills in the command lines, asking only for those of processes that didn't listen before.
func (p *ports) name(ctx context.Context, found []Listener) {
	have, missing := map[int][]string{}, map[int]bool{}
	for _, l := range found {
		if args, ok := p.args[l.PID]; ok {
			have[l.PID] = args
		} else {
			missing[l.PID] = true
		}
	}
	commands := psCommands(ctx, missing)
	for pid := range missing {
		have[pid] = commands[pid] // or nothing, so as not to ask again at each look
	}
	for i := range found {
		if args := have[found[i].PID]; len(args) > 0 {
			found[i].Exe, found[i].Args = args[0], args[1:]
		}
	}
	p.args = have
}

// connections lists the ports a process is connected to.
func connections(pid int) []int {
	list, _ := procInfo(2, uintptr(pid), 1, 0, make([]byte, 4<<10))
	var to []int
	for _, s := range sockets(uint32(pid), list, make([]byte, 1024)) {
		if s.state == connected {
			to = append(to, s.to)
		}
	}
	return to
}

// socket is one of a process's TCP sockets.
type socket struct {
	Listener
	file  uint32
	to    int // the port at the other end
	state int
}

const (
	closed    = 0
	listening = 1
	connected = 4
)

// over says whether it is what is left of a connection that has ended.
func (s socket) over() bool { return s.state > connected || s.state == closed && s.to != 0 }

// sockets asks for each TCP socket in a process's list of files. one is room for an answer.
func sockets(pid uint32, list, one []byte) []socket {
	var all []socket
	for ; len(list) >= 8; list = list[8:] {
		if binary.LittleEndian.Uint32(list[4:]) != 2 { // not a socket
			continue
		}
		if info, ok := procInfo(3, uintptr(pid), 3, uintptr(binary.LittleEndian.Uint32(list)), one); ok {
			if s, ok := parseSocket(info); ok {
				s.file = binary.LittleEndian.Uint32(list)
				all = append(all, s)
			}
		}
	}
	return all
}

// parseSocket reads a struct socket_fdinfo, as sys/proc_info.h lays it out: 24 bytes on the file, then on the socket,
// whose kind is at 232 and whose addresses start at 240.
func parseSocket(b []byte) (socket, bool) {
	const kind, tcp = 24 + 232, 24 + 240
	if len(b) < tcp+84 || binary.LittleEndian.Uint32(b[kind:]) != 2 {
		return socket{}, false
	}
	in := b[tcp:]
	port := func(at int) int { return int(binary.BigEndian.Uint16(in[at:])) }
	s := socket{Listener: Listener{Port: port(4), ID: binary.LittleEndian.Uint64(in[8:])}, to: port(0), state: int(int32(binary.LittleEndian.Uint32(in[80:])))}
	if in[24]&1 != 0 { // IPv4, in the last four of sixteen bytes
		s.Bind = address(in[60:64])
	} else {
		s.Bind = address(in[48:64])
	}
	s.Host = reach(s.Bind)
	return s, true
}

// procInfo is the call under proc_listpids, proc_pidinfo and proc_pidfdinfo. The buffer grows until the answer fits.
func procInfo(call, pid, flavor, arg uintptr, buf []byte) ([]byte, bool) {
	for {
		n, _, err := syscall.Syscall6(syscall.SYS_PROC_INFO, call, pid, flavor, arg, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if err != 0 || n == 0 || int(n) > len(buf) {
			return nil, false
		}
		if int(n) < len(buf) {
			return buf[:n], true
		}
		buf = make([]byte, 2*len(buf))
	}
}

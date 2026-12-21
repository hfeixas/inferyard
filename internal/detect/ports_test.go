package detect

import (
	"net"
	"syscall"
	"testing"
	"time"
)

func (p *ports) on(t *testing.T, port int) (Listener, bool) {
	t.Helper()
	all, err := p.look(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range all {
		if l.Port == port {
			return l, true
		}
	}
	return Listener{}, false
}

func TestAPortIsSeenWhenItOpensAndWhenItCloses(t *testing.T) {
	var p ports
	p.look(t.Context())
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	first, ok := p.on(t, port)
	if !ok || first.Host != "127.0.0.1" || first.PID != syscall.Getpid() || first.Exe == "" {
		t.Fatalf("%v %+v", ok, first)
	}
	if again, _ := p.on(t, port); again.ID != first.ID || again.Exe != first.Exe {
		t.Errorf("it changed by itself: %+v then %+v", first, again)
	}
	l.Close()
	if _, ok := p.on(t, port); ok {
		t.Error("a closed port is still there")
	}
	if l, err = net.Listen("tcp", l.Addr().String()); err != nil {
		t.Skip("the port was taken by another program")
	}
	defer l.Close()
	if again, ok := p.on(t, port); !ok || again.ID == first.ID {
		t.Error("closed and opened again, it passed for the same")
	}
}

// vLLM takes its port first, loads the model, and listens minutes later. Nothing in the process's list of files changes
// when it does.
func TestAPortTakenLongBeforeItListensIsSeen(t *testing.T) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	name, _ := syscall.Getsockname(fd)
	port := name.(*syscall.SockaddrInet4).Port
	var p ports
	for range 3 {
		if _, ok := p.on(t, port); ok {
			t.Fatal("it doesn't listen yet")
		}
	}
	if err := syscall.Listen(fd, 1); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.on(t, port); !ok {
		t.Error("it listens, and wasn't seen")
	}
}

// BenchmarkLook gives the processor time of one look, its helpers' included.
func BenchmarkLook(b *testing.B) {
	used := func() (all time.Duration) {
		for _, who := range []int{syscall.RUSAGE_SELF, syscall.RUSAGE_CHILDREN} {
			var r syscall.Rusage
			syscall.Getrusage(who, &r)
			all += time.Duration(r.Utime.Nano() + r.Stime.Nano())
		}
		return all
	}
	var p ports
	p.look(b.Context())
	began := used()
	for b.Loop() {
		p.look(b.Context())
		time.Sleep(100 * time.Millisecond)
	}
	b.ReportMetric(float64((used()-began).Microseconds())/float64(b.N)/1000, "ms-processor/look")
}

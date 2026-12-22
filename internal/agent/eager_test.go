package agent

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// short listens the way Python's web server does, with room for five new connections.
func short(t *testing.T) net.Listener {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(fd, 5); err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(fd), "short")
	defer f.Close()
	l, err := net.FileListener(f)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// slowly takes one connection at a time off the line, as a busy program does.
type slowly struct{ net.Listener }

func (s slowly) Accept() (net.Conn, error) { time.Sleep(time.Millisecond); return s.Listener.Accept() }

func TestABurstIsNotLost(t *testing.T) {
	var seen atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen.Add(1)
		w.Write(body)
	}))
	srv.Listener.Close()
	srv.Listener = slowly{short(t)}
	srv.Start()
	defer srv.Close()
	ask := func(by http.RoundTripper, n int) (lost int, last error) {
		var mu sync.Mutex
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				want := fmt.Sprintf(`{"n":%d}`, i)
				req, _ := http.NewRequest("POST", srv.URL, bytes.NewReader([]byte(want)))
				res, err := by.RoundTrip(req)
				got := []byte(nil)
				if err == nil {
					got, _ = io.ReadAll(res.Body)
					res.Body.Close()
				}
				if string(got) != want {
					mu.Lock()
					lost, last = lost+1, err
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		return lost, last
	}
	plain := &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 8}
	defer plain.CloseIdleConnections()
	without, _ := ask(plain, 40)
	seen.Store(0)
	if lost, err := ask(eager{plain}, 40); lost > 0 {
		t.Errorf("%d of 40 were lost: %v", lost, err)
	}
	if seen.Load() != 40 {
		t.Errorf("40 requests were answered %d times", seen.Load())
	}
	t.Logf("without asking again, %d of 40 are lost here", without)
}

// What was being worked on when the server went isn't asked again, and neither is a server that isn't there.
func TestWorkIsNotAskedForTwice(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" { // an agent that runs on this machine has found the port, and wants to know what it is
			w.WriteHeader(404)
			return
		}
		asked.Add(1)
		io.ReadAll(r.Body)
		time.Sleep(unseen + 50*time.Millisecond)
		c, _, _ := w.(http.Hijacker).Hijack()
		c.(*net.TCPConn).SetLinger(0) // a reset, as when a program dies
		c.Close()
	}))
	defer srv.Close()
	by := eager{&http.Transport{Proxy: nil}}
	req, _ := http.NewRequest("POST", srv.URL, bytes.NewReader([]byte("{}")))
	if _, err := by.RoundTrip(req); err == nil || asked.Load() != 1 {
		t.Errorf("asked %d times, and got %v", asked.Load(), err)
	}
	srv.Close()
	began := time.Now()
	req, _ = http.NewRequest("POST", srv.URL, bytes.NewReader([]byte("{}")))
	if _, err := by.RoundTrip(req); err == nil || time.Since(began) > 100*time.Millisecond {
		t.Errorf("a server that isn't there was tried for %v: %v", time.Since(began), err)
	}
}

package gateway

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hfeixas/inferyard/internal/trust"
)

// Files are a certificate of the user's own, for browsers and tools that connect with https. It is read again when it
// changes, so it can be renewed while the gateway runs.
type Files struct {
	Cert, Key string

	mu     sync.Mutex
	made   time.Time
	looked time.Time
	last   *tls.Certificate
}

func (f *Files) get() (*tls.Certificate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.last != nil && time.Since(f.looked) < time.Minute {
		return f.last, nil
	}
	f.looked = time.Now()
	info, err := os.Stat(f.Cert)
	if err == nil && f.last != nil && info.ModTime().Equal(f.made) {
		return f.last, nil
	}
	c, err := tls.LoadX509KeyPair(f.Cert, f.Key)
	if err != nil {
		if f.last != nil { // half written, perhaps: the old one will do until the next look
			return f.last, nil
		}
		return nil, err
	}
	f.last = &c
	if info != nil {
		f.made = info.ModTime()
	}
	return f.last, nil
}

// Serve answers on l until ctx ends: plain HTTP and HTTPS on the same port. Agents always use HTTPS and know the gateway
// by its own certificate; own, when there is one, is for everybody else, and then plain HTTP is only for this machine.
func (g *Gateway) Serve(ctx context.Context, l net.Listener, own *Files) error {
	if own != nil {
		if _, err := own.get(); err != nil {
			return err
		}
	}
	g.telemetry = newTraceExporter(g.log)
	defer g.telemetry.close(2 * time.Second) // after requests under way have had their chance to finish
	defer g.market.close()
	handler := g.Handler()
	g.gather()
	go g.gatherOn(ctx)
	go g.watch(ctx)
	go g.stock(ctx)
	go g.accounts.keepUp(ctx)
	if own != nil {
		handler = secureOnly(handler)
	}
	var in arriving
	s := &http.Server{Handler: handler, ConnState: in.state, ReadHeaderTimeout: 20 * time.Second, IdleTimeout: 3 * time.Minute, ErrorLog: g.quietly(),
		// Named here because the web server sets up HTTP/2 only once, and the plain half may come first.
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}, GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if own != nil && !trust.IsAgent(hello) {
				return own.get()
			}
			return &g.identity.Certificate, nil
		}}}
	both := &split{Listener: l, plain: make(chan net.Conn), secure: make(chan net.Conn), done: make(chan struct{})}
	go both.run()
	s.RegisterOnShutdown(g.events.end)
	stopped := make(chan struct{})
	var serving sync.WaitGroup
	serving.Add(2)
	go func() {
		defer close(stopped)
		<-ctx.Done()
		both.stop()
		serving.Wait() // now each connection that was taken is known to the server, which lets it finish
		wait, cancel := context.WithTimeout(context.Background(), cmp.Or(g.Finish, 5*time.Second))
		defer cancel()
		over := g.retire(wait)
		in.settle()
		if s.Shutdown(wait) != nil {
			s.Close()
		}
		cancel()
		<-over
		g.fleet.leave()
	}()
	ended := make(chan error, 2)
	go func() { defer serving.Done(); ended <- s.Serve(side{both, both.plain}) }()
	go func() { defer serving.Done(); ended <- s.ServeTLS(side{both, both.secure}, "", "") }()
	if err := <-ended; !errors.Is(err, http.ErrServerClosed) {
		s.Close()
		return err
	}
	<-stopped // answers under way get their few seconds
	return nil
}

// arriving counts the connections whose first request is still on its way. The web server drops such a request without a
// word once it is told to shut down.
type arriving struct {
	conns sync.Map
	n     atomic.Int32
}

func (a *arriving) state(c net.Conn, s http.ConnState) {
	if s == http.StateNew {
		a.conns.Store(c, true)
		a.n.Add(1)
	} else if _, was := a.conns.LoadAndDelete(c); was {
		a.n.Add(-1)
	}
}

// settle waits for them, though not for one that says nothing.
func (a *arriving) settle() {
	for late, calm := time.Now().Add(unsaid), 0; calm < 2 && time.Now().Before(late); time.Sleep(10 * time.Millisecond) {
		if calm++; a.n.Load() > 0 {
			calm = 0
		}
	}
}

// secureOnly sends plain HTTP from other machines to HTTPS: a key should cross a network in the open once at most.
func secureOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if ip := net.ParseIP(host); r.TLS != nil || (ip != nil && ip.IsLoopback()) || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == "GET" || r.Method == "HEAD" {
			http.Redirect(w, r, "https://"+r.Host+r.URL.RequestURI(), http.StatusTemporaryRedirect)
			return
		}
		http.Error(w, "This gateway takes only https from other machines.", http.StatusForbidden)
	})
}

// split hands each connection to the plain or the secure server by its first byte, which it only looks at.
type split struct {
	net.Listener
	plain, secure chan net.Conn
	done          chan struct{} // closed when no more connections will come, and err says why
	err           error
	stopping      atomic.Bool
	unsorted      sync.WaitGroup
}

// unsaid is how long somebody who has connected may take to begin asking once the gateway is stopping.
const unsaid = time.Second

// stop takes no new connections, and returns when those already taken are with their server.
func (s *split) stop() {
	s.stopping.Store(true)
	s.Listener.Close()
	<-s.done
}

func (s *split) run() {
	for {
		c, err := s.Accept()
		if err != nil {
			if errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) || errors.Is(err, syscall.ECONNABORTED) {
				time.Sleep(20 * time.Millisecond) // it will pass
				continue
			}
			if s.err = err; s.stopping.Load() {
				s.err = http.ErrServerClosed
				sorted := make(chan struct{})
				go func() { s.unsorted.Wait(); close(sorted) }()
				select {
				case <-sorted:
				case <-time.After(unsaid):
				}
			}
			close(s.done)
			return
		}
		s.unsorted.Add(1)
		go func() {
			defer s.unsorted.Done()
			to := s.plain
			switch first, err := peek(c); {
			case err != nil:
				c.Close()
				return
			case first == 0x16: // how every TLS connection begins
				to = s.secure
			}
			select {
			case to <- c:
			case <-s.done:
				c.Close()
			}
		}()
	}
}

func peek(c net.Conn) (byte, error) {
	t, ok := c.(*net.TCPConn)
	if !ok {
		return 0, errors.New("not a TCP connection")
	}
	raw, err := t.SyscallConn()
	if err != nil {
		return 0, err
	}
	t.SetReadDeadline(time.Now().Add(20 * time.Second))
	defer t.SetReadDeadline(time.Time{})
	var b [1]byte
	var n int
	var got error
	err = raw.Read(func(fd uintptr) bool {
		for {
			n, _, got = syscall.Recvfrom(int(fd), b[:], syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
			if got != syscall.EINTR {
				return got != syscall.EAGAIN && got != syscall.EWOULDBLOCK
			}
		}
	})
	if err == nil && got == nil && n == 0 {
		err = net.ErrClosed
	}
	return b[0], errors.Join(err, got)
}

// side is one of the two, as a listener of its own.
type side struct {
	*split
	conns chan net.Conn
}

func (s side) Accept() (net.Conn, error) {
	select {
	case c := <-s.conns:
		return c, nil
	case <-s.done:
		return nil, s.err
	}
}

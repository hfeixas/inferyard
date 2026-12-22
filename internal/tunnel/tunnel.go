// Package tunnel lets the gateway reach a machine that only the machine itself can open connections from. The agent
// dials the gateway and keeps a few spare connections there; the gateway sends ordinary HTTP requests down them, and the
// agent answers as a server would. One connection carries one request at a time, so an answer streams as it is written
// and a client that goes away closes just its own.
package tunnel

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"syscall"
	"time"
)

const protocol = "inferyard-tunnel/1"

// Pool is the gateway's side: the spare connections of one machine.
type Pool struct {
	mu     sync.Mutex
	spare  []net.Conn
	out    map[*lent]bool // those with a request on them, or kept for the next one
	more   chan struct{}  // told when there may be a spare
	closed chan struct{}
	once   sync.Once
}

// most is how many spare connections a machine may keep here.
const most = 64

func NewPool() *Pool {
	return &Pool{out: map[*lent]bool{}, more: make(chan struct{}, 1), closed: make(chan struct{})}
}

// Close cuts the machine off: every connection to it ends, with whatever is on it.
func (p *Pool) Close() {
	p.once.Do(func() { close(p.closed) })
	p.mu.Lock()
	all := p.spare
	for c := range p.out {
		all = append(all, c.Conn)
	}
	p.spare, p.out = nil, map[*lent]bool{}
	p.mu.Unlock()
	for _, c := range all {
		c.Close()
	}
}

// lent is a connection that requests are sent on.
type lent struct {
	net.Conn
	p *Pool
}

func (c *lent) Close() error {
	c.p.mu.Lock()
	delete(c.p.out, c)
	c.p.mu.Unlock()
	return c.Conn.Close()
}

func (p *Pool) lend(c net.Conn) (net.Conn, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.closed:
		c.Close()
		return nil, ErrGone
	default:
	}
	l := &lent{c, p}
	p.out[l] = true
	return l, nil
}

func (p *Pool) keep(c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.closed:
		return false
	default:
	}
	if len(p.spare) >= most {
		p.spare = slices.DeleteFunc(p.spare, func(old net.Conn) bool {
			dead := !alive(old)
			if dead {
				old.Close()
			}
			return dead
		})
		if len(p.spare) >= most {
			return false
		}
	}
	p.spare = append(p.spare, c)
	p.tell()
	return true
}

func (p *Pool) tell() {
	select {
	case p.more <- struct{}{}:
	default:
	}
}

// newest is the spare that came last and is still open. Older ones may be from before the machine restarted or moved to
// another network.
func (p *Pool) newest() net.Conn {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.spare) > 0 {
		c := p.spare[len(p.spare)-1]
		p.spare = p.spare[:len(p.spare)-1]
		if alive(c) {
			if len(p.spare) > 0 {
				p.tell() // another may be waiting
			}
			return c
		}
		c.Close()
	}
	return nil
}

// Retire gives back the spare connections but a few, so that the agent opens others: to the gateway that comes next.
func (p *Pool) Retire(but int) {
	p.mu.Lock()
	n := max(0, len(p.spare)-but)
	back := slices.Clone(p.spare[:n])
	p.spare = slices.Clone(p.spare[n:])
	p.mu.Unlock()
	for _, c := range back {
		c.Close()
	}
}

// Busy is how many connections have a request on them, or had one a moment ago.
func (p *Pool) Busy() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.out)
}

var ErrGone = errors.New("the machine is not connected")

func (p *Pool) take(ctx context.Context) (net.Conn, error) {
	wait := time.NewTimer(10 * time.Second)
	defer wait.Stop()
	for {
		if c := p.newest(); c != nil {
			return p.lend(c)
		}
		select {
		case <-p.more:
		case <-p.closed:
			return nil, ErrGone
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait.C:
			return nil, ErrGone
		}
	}
}

// Transport sends requests to the machine, whatever host their address names.
func (p *Pool) Transport() *http.Transport {
	return &http.Transport{
		DialContext:         func(ctx context.Context, _, _ string) (net.Conn, error) { return p.take(ctx) },
		MaxIdleConnsPerHost: 8, IdleConnTimeout: 60 * time.Second, DisableCompression: true,
	}
}

// Accept turns an agent's request into a spare connection of its pool.
func (p *Pool) Accept(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upgrade") != protocol {
		http.Error(w, "this address is for an Inferyard agent", http.StatusUpgradeRequired)
		return
	}
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "this connection can't be kept", http.StatusInternalServerError)
		return
	}
	conn.SetDeadline(time.Time{})
	keepAlive(conn)
	if _, err := fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", protocol); err != nil {
		conn.Close()
		return
	}
	if !p.keep(conn) {
		conn.Close()
	}
}

// lost is how long the other side may leave what we sent unanswered before the connection counts as broken.
const lost = 30 * time.Second

func tcp(c net.Conn) *net.TCPConn {
	if t, ok := c.(*tls.Conn); ok {
		c = t.NetConn()
	}
	t, _ := c.(*net.TCPConn)
	return t
}

// keepAlive notices a link that broke without a word, whether it was idle or in the middle of something.
func keepAlive(c net.Conn) {
	t := tcp(c)
	if t == nil {
		return
	}
	t.SetKeepAliveConfig(net.KeepAliveConfig{Enable: true, Idle: 15 * time.Second, Interval: 10 * time.Second, Count: 3})
	if raw, err := t.SyscallConn(); err == nil {
		raw.Control(func(fd uintptr) { giveUpAfter(int(fd), lost) })
	}
}

// alive says whether a spare connection is still open. Nothing is ever sent on one before it is used, so anything there
// is to read is its end.
func alive(c net.Conn) bool {
	t := tcp(c)
	if t == nil {
		return true
	}
	raw, err := t.SyscallConn()
	if err != nil {
		return false
	}
	open := false
	err = raw.Read(func(fd uintptr) bool {
		var b [1]byte
		_, _, err := syscall.Recvfrom(int(fd), b[:], syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
		open = err == syscall.EAGAIN || err == syscall.EWOULDBLOCK || err == syscall.EINTR
		return true
	})
	return err == nil && open
}

// ErrStranger is what a gateway says to a machine that hasn't reported to it.
var ErrStranger = errors.New("the gateway has no report from this machine yet")

// Dial opens one connection from an agent to the gateway's tunnel address. secure is how it knows the gateway; nil for
// plain HTTP.
func Dial(ctx context.Context, gateway *url.URL, secure *tls.Config, path string, header http.Header) (net.Conn, error) {
	host := gateway.Host
	if gateway.Port() == "" {
		host = net.JoinHostPort(gateway.Hostname(), map[string]string{"https": "443"}[gateway.Scheme])
		if gateway.Scheme != "https" {
			host = net.JoinHostPort(gateway.Hostname(), "80")
		}
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	keepAlive(conn)
	if secure != nil {
		c := tls.Client(conn, secure)
		if err := c.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, err
		}
		conn = c
	}
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	req := &http.Request{Method: "POST", URL: &url.URL{Path: path}, Host: gateway.Host, Header: header.Clone()}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", protocol)
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	res, err := http.ReadResponse(reader, req)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		conn.Close()
		if res.StatusCode == http.StatusConflict {
			return nil, ErrStranger
		}
		return nil, fmt.Errorf("the gateway answered %s", res.Status)
	}
	conn.SetDeadline(time.Time{})
	return &buffered{conn, reader}, nil
}

// buffered is a connection whose first bytes may already have been read.
type buffered struct {
	net.Conn
	r *bufio.Reader
}

func (b *buffered) Read(p []byte) (int, error) { return b.r.Read(p) }

// Serve keeps spare connections open to the gateway and answers what comes down them, until ctx ends. It keeps more
// spares while it is busy, so many requests at once don't wait for connections. report is told of each failure to connect,
// and nil once connected again. Answers under way when ctx ends have until finish to end as well.
func Serve(ctx context.Context, spare int, finish time.Duration, dial func(context.Context) (net.Conn, error), handler http.Handler, report func(error)) {
	l := &dialled{conns: make(chan net.Conn), done: make(chan struct{})}
	want := make(chan struct{}, most)
	var mu sync.Mutex
	idle, busy, coming := map[net.Conn]bool{}, 0, 0
	fill := func() { // the caller holds the lock
		for enough := min(max(spare, busy), most/2); len(idle)+coming < enough; coming++ {
			want <- struct{}{}
		}
	}
	live, cut := context.WithCancel(context.WithoutCancel(ctx))
	defer cut()
	server := &http.Server{Handler: handler, BaseContext: func(net.Listener) context.Context { return live }, ConnState: func(c net.Conn, s http.ConnState) {
		mu.Lock()
		defer mu.Unlock()
		switch s {
		case http.StateNew:
			coming--
			idle[c] = true
		case http.StateActive:
			busy++
			delete(idle, c)
		case http.StateIdle:
			busy--
			idle[c] = true
		default:
			if !idle[c] {
				busy--
			}
			delete(idle, c)
		}
		fill()
	}}
	go server.Serve(l)
	defer server.Close()
	mu.Lock()
	fill()
	mu.Unlock()
	var wg sync.WaitGroup
	for range 8 { // each connection takes a few trips to a gateway that may be far away
		wg.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-want:
				}
				for pause := 500 * time.Millisecond; ; pause = min(pause*2, 10*time.Second) {
					conn, err := dial(ctx)
					if ctx.Err() != nil {
						if err == nil {
							conn.Close()
						}
						return
					}
					report(err)
					if err == nil {
						l.conns <- conn
						break
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(pause):
					}
				}
			}
		})
	}
	wg.Wait()
	close(l.done)
	mu.Lock()
	for c := range idle { // the gateway asks the next agent instead
		c.Close()
	}
	mu.Unlock()
	last, stop := context.WithTimeout(live, finish)
	defer stop()
	server.Shutdown(last)
}

// dialled is a listener whose connections are the ones we opened.
type dialled struct {
	conns chan net.Conn
	done  chan struct{}
}

func (d *dialled) Accept() (net.Conn, error) {
	select {
	case c := <-d.conns:
		return c, nil
	case <-d.done:
		return nil, net.ErrClosed
	}
}
func (d *dialled) Close() error   { return nil }
func (d *dialled) Addr() net.Addr { return &net.TCPAddr{} }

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
	"sync"
	"time"
)

const protocol = "switchyard-tunnel/1"

// Pool is the gateway's side: the spare connections of one machine.
type Pool struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func NewPool() *Pool { return &Pool{conns: make(chan net.Conn, 64), closed: make(chan struct{})} }

// Close drops every spare connection. Requests already under way finish or fail by themselves.
func (p *Pool) Close() {
	p.once.Do(func() { close(p.closed) })
	for {
		select {
		case c := <-p.conns:
			c.Close()
		default:
			return
		}
	}
}

var ErrGone = errors.New("the machine is not connected")

func (p *Pool) take(ctx context.Context) (net.Conn, error) {
	wait := time.NewTimer(10 * time.Second)
	defer wait.Stop()
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.closed:
		return nil, ErrGone
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-wait.C:
		return nil, ErrGone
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
		http.Error(w, "this address is for a switchyard agent", http.StatusUpgradeRequired)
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
	select {
	case <-p.closed:
		conn.Close()
	case p.conns <- conn:
	default:
		conn.Close() // more spares than anyone needs
	}
}

func keepAlive(c net.Conn) {
	if t, ok := c.(*tls.Conn); ok {
		c = t.NetConn()
	}
	if t, ok := c.(*net.TCPConn); ok {
		t.SetKeepAliveConfig(net.KeepAliveConfig{Enable: true, Idle: 15 * time.Second, Interval: 10 * time.Second, Count: 3})
	}
}

// Dial opens one connection from an agent to the gateway's tunnel address.
func Dial(ctx context.Context, gateway *url.URL, path string, header http.Header) (net.Conn, error) {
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
	if gateway.Scheme == "https" {
		secure := tls.Client(conn, &tls.Config{ServerName: gateway.Hostname(), NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12})
		if err := secure.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, err
		}
		conn = secure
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

// Serve keeps spare connections open to the gateway and answers what comes down them, until ctx ends. lost is told of
// each failure to connect, and nil once connected again.
func Serve(ctx context.Context, spare int, dial func(context.Context) (net.Conn, error), handler http.Handler, lost func(error)) {
	l := &dialled{conns: make(chan net.Conn), done: make(chan struct{})}
	want := make(chan struct{}, 1024)
	var mu sync.Mutex
	idle := map[net.Conn]bool{}
	server := &http.Server{Handler: handler, IdleTimeout: 0, BaseContext: func(net.Listener) context.Context { return ctx }, ConnState: func(c net.Conn, s http.ConnState) {
		mu.Lock()
		was := idle[c]
		switch s {
		case http.StateNew, http.StateIdle:
			idle[c] = true
		default:
			delete(idle, c)
		}
		short := len(idle) < spare
		mu.Unlock()
		if was && short { // one was taken into use, or closed: another takes its place
			select {
			case want <- struct{}{}:
			default:
			}
		}
	}}
	go server.Serve(l)
	defer server.Close()
	defer close(l.done)
	for range spare {
		want <- struct{}{}
	}
	pause := time.Duration(0)
	for {
		select {
		case <-ctx.Done():
			return
		case <-want:
		}
		for {
			conn, err := dial(ctx)
			lost(err)
			if err == nil {
				pause = 0
				l.conns <- conn
				break
			}
			pause = min(max(pause*2, 500*time.Millisecond), 10*time.Second)
			select {
			case <-ctx.Done():
				return
			case <-time.After(pause):
			}
		}
	}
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

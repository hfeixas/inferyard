package tunnel

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func pair(t *testing.T, spare int, handler http.HandlerFunc) *http.Client {
	t.Helper()
	pool := NewPool()
	gw := httptest.NewServer(http.HandlerFunc(pool.Accept))
	u, _ := url.Parse(gw.URL)
	ctx, stop := context.WithCancel(context.Background())
	go Serve(ctx, spare, 0, func(ctx context.Context) (net.Conn, error) { return Dial(ctx, u, nil, "/t", http.Header{}) }, handler, func(error) {})
	t.Cleanup(func() { stop(); pool.Close(); gw.Close() })
	return &http.Client{Transport: pool.Transport(), Timeout: 10 * time.Second}
}

func TestStreamsAsItIsWritten(t *testing.T) {
	next := make(chan struct{})
	c := pair(t, 2, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "one")
		w.(http.Flusher).Flush()
		<-next
		fmt.Fprintln(w, "two")
	})
	res, err := c.Get("http://machine/x")
	if err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(res.Body)
	if !lines.Scan() || lines.Text() != "one" {
		t.Fatal("the first line should arrive before the second is written")
	}
	close(next)
	if !lines.Scan() || lines.Text() != "two" {
		t.Fatal("the second line is missing")
	}
}

func TestManyAtOnceAndMoreThanTheSpares(t *testing.T) {
	c := pair(t, 2, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		time.Sleep(50 * time.Millisecond)
		w.Write(body)
	})
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Go(func() {
			want := strings.Repeat(fmt.Sprint(i), 5000)
			res, err := c.Post("http://machine/x", "text/plain", strings.NewReader(want))
			if err != nil {
				t.Error(err)
				return
			}
			defer res.Body.Close()
			if got, _ := io.ReadAll(res.Body); string(got) != want {
				t.Errorf("request %d got someone else's answer", i)
			}
		})
	}
	wg.Wait()
}

func TestAClientThatLeavesStopsTheWork(t *testing.T) {
	stopped := make(chan struct{})
	c := pair(t, 1, func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(stopped)
	})
	ctx, leave := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://machine/x", nil)
	if _, err := c.Do(req); err != nil {
		t.Fatal(err)
	}
	leave()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("the machine kept working for a client that had gone")
	}
}

// An agent that restarts leaves its spare connections behind, closed. The next requests must not be sent down those.
func TestARestartedAgentIsReachedAtOnce(t *testing.T) {
	pool, gateway := gatewayWith(t)
	hello := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "hello") })
	run := func() context.CancelFunc {
		ctx, stop := context.WithCancel(context.Background())
		go Serve(ctx, 4, 0, func(ctx context.Context) (net.Conn, error) { return Dial(ctx, gateway, nil, "/", http.Header{}) }, hello, func(error) {})
		time.Sleep(150 * time.Millisecond)
		return stop
	}
	run()()
	time.Sleep(50 * time.Millisecond)
	defer run()()
	client := &http.Client{Transport: pool.Transport()}
	for i := range 6 {
		res, err := client.Post("http://machine/", "text/plain", strings.NewReader("hi"))
		if err != nil {
			t.Fatalf("request %d: %v", i+1, err)
		}
		res.Body.Close()
	}
}

// Many agents of a coding tool can start at once, and a machine may be far away.
func TestABurstOverASlowLink(t *testing.T) {
	pool, gateway := gatewayWith(t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go Serve(ctx, 4, 0, func(ctx context.Context) (net.Conn, error) {
		time.Sleep(50 * time.Millisecond)
		return Dial(ctx, gateway, nil, "/", http.Header{})
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}), func(error) {})
	time.Sleep(400 * time.Millisecond)
	client := &http.Client{Transport: pool.Transport()}
	began := time.Now()
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			res, err := client.Post("http://machine/", "text/plain", strings.NewReader("hi"))
			if err != nil {
				t.Error(err)
				return
			}
			t.Cleanup(func() { res.Body.Close() })
		})
	}
	wg.Wait()
	if took := time.Since(began); took > time.Second {
		t.Errorf("40 requests at once took %v to be taken up", took)
	}
}

func gatewayWith(t *testing.T) (*Pool, *url.URL) {
	pool := NewPool()
	server := httptest.NewServer(http.HandlerFunc(pool.Accept))
	t.Cleanup(func() { pool.Close(); server.CloseClientConnections(); server.Close() })
	u, _ := url.Parse(server.URL)
	return pool, u
}

// An agent that is stopped goes on with what it is passing on, and asks for nothing new.
func TestAnAnswerIsFinishedWhenTheAgentStops(t *testing.T) {
	slow, begun := make(chan struct{}), make(chan struct{}, 1)
	p := NewPool()
	gw := httptest.NewServer(http.HandlerFunc(p.Accept))
	defer gw.Close()
	u, _ := url.Parse(gw.URL)
	ctx, stop := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() {
		defer close(over)
		Serve(ctx, 3, 10*time.Second, func(ctx context.Context) (net.Conn, error) { return Dial(ctx, u, nil, "/", http.Header{}) }, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, "first ")
			w.(http.Flusher).Flush()
			begun <- struct{}{}
			select {
			case <-slow:
				fmt.Fprint(w, "and last")
			case <-r.Context().Done():
			}
		}), func(error) {})
	}()
	res, err := (&http.Client{Transport: p.Transport()}).Get("http://x/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	<-begun
	stop()
	time.Sleep(200 * time.Millisecond)
	if c := p.newest(); c != nil {
		t.Error("a spare connection stayed open after the agent was stopped")
	}
	close(slow)
	if all, err := io.ReadAll(res.Body); err != nil || string(all) != "first and last" {
		t.Errorf("the answer was cut: %q %v", all, err)
	}
	select {
	case <-over:
	case <-time.After(3 * time.Second):
		t.Error("the agent stays after its last answer")
	}
}

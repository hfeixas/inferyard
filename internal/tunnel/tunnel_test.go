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
	go Serve(ctx, spare, func(ctx context.Context) (net.Conn, error) { return Dial(ctx, u, "/t", http.Header{}) }, handler, func(error) {})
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

package detect

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestBehindFindsWhoAnswers(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(600 * time.Millisecond)
		io.WriteString(w, `{"choices":[]}`)
	}))
	defer engine.Close()
	to, _ := url.Parse(engine.URL)
	proxy := httptest.NewServer(httputil.NewSingleHostReverseProxy(to))
	defer proxy.Close()
	port := func(raw string) int { u, _ := url.Parse(raw); n, _ := strconv.Atoi(u.Port()); return n }
	s := Server{Port: port(proxy.URL), Base: proxy.URL, pid: os.Getpid()}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	found := make(chan int, 1)
	go func() { found <- s.Behind(ctx, map[int]bool{port(engine.URL): true, 1: true}) }()
	if api, err := Answers(ctx, s, "any-name", 24); err != nil || api != "chat" {
		t.Fatal(api, err)
	}
	if got := <-found; got != port(engine.URL) {
		t.Errorf("got :%d, want :%d", got, port(engine.URL))
	}
}

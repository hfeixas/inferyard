package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

// The agent as it really runs, with a server that starts and stops beside it. Whatever ran before is left out of it.
func TestAServerIsOfferedWithinTenSecondsAndGoneWithinFive(t *testing.T) {
	if testing.Short() {
		t.Skip("it takes about ten seconds")
	}
	t.Parallel()
	var last atomic.Pointer[Report]
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/report" {
			var now Report
			json.NewDecoder(r.Body).Decode(&now)
			last.Store(&now)
		}
	}))
	defer gw.Close()
	u, _ := url.Parse(gw.URL)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	finder := new(detect.Finder)
	a := New(Options{Gateway: u, Token: "join", Plain: true, ID: "id", Name: "box", Log: slog.New(slog.DiscardHandler), Find: func(ctx context.Context, o detect.Options) ([]detect.Server, error) {
		o.Skip = map[int]bool{}
		for p := 1024; p < 65536; p++ { // other programs, and other tests, are none of this test's business
			o.Skip[p] = p != port
		}
		return finder.Find(ctx, o)
	}})
	go a.Run(t.Context())
	time.Sleep(time.Second)

	if l, err = net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port)); err != nil {
		t.Skip("the port was taken by another program")
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"m","owned_by":"vllm"}]}`)
		case "/v1/chat/completions":
			io.WriteString(w, `{"choices":[{"message":{"content":"."}}]}`)
		default:
			http.NotFound(w, r)
		}
	})}
	go srv.Serve(l)
	wait := func(what string, limit time.Duration, ok func([]detect.Server) bool) {
		t.Helper()
		for began := time.Now(); ; time.Sleep(20 * time.Millisecond) {
			if r := last.Load(); r != nil && ok(r.Servers) {
				t.Logf("%s after %.1f s", what, time.Since(began).Seconds())
				return
			}
			if time.Since(began) > limit {
				t.Fatalf("not %s after %v: %+v", what, limit, last.Load())
			}
		}
	}
	wait("offered", 10*time.Second, func(s []detect.Server) bool { return len(s) == 1 && s[0].State == detect.Ready })
	time.Sleep(time.Second)
	srv.Close()
	wait("gone", 5*time.Second, func(s []detect.Server) bool { return len(s) == 0 })
}

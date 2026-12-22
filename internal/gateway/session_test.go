package gateway

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSigningIn(t *testing.T) {
	dir := t.TempDir()
	g, fresh, err := New(dir, "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(g.Handler())
	defer srv.Close()
	browser := func() *http.Client { jar, _ := cookiejar.New(nil); return &http.Client{Jar: jar} }
	do := func(c *http.Client, method, path, body string) int {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Origin", srv.URL)
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res.StatusCode
	}
	one, two := browser(), browser()
	if do(one, "GET", "/api/keys", "") != 401 || do(one, "POST", "/api/session", `{"key":"iy_admin_wrong"}`) != 401 || do(one, "GET", "/api/keys", "") != 401 {
		t.Fatal("a stranger got in")
	}
	for _, b := range []*http.Client{one, two} {
		if do(b, "POST", "/api/session", `{"key":"`+fresh.Admin+`"}`) != 204 || do(b, "GET", "/api/keys", "") != 200 {
			t.Fatal("the admin key doesn't sign in")
		}
	}
	saved, _ := os.ReadFile(g.store.path)
	req, _ := http.NewRequest("GET", srv.URL, nil)
	for _, c := range one.Jar.Cookies(req.URL) {
		if strings.Contains(c.Value, fresh.Admin) || strings.Contains(string(saved), c.Value) {
			t.Error("a key is kept where it can be read")
		}
		req.AddCookie(c)
	}

	// Ending one ends only that one, for whoever has a copy of its cookie too.
	if do(one, "DELETE", "/api/session", "") != 204 || do(two, "GET", "/api/keys", "") != 200 {
		t.Error("signing out one browser signed out another")
	}
	req.URL.Path = "/api/keys"
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 401 {
		t.Error("a stolen cookie outlived its session")
	}

	// A gateway that starts again remembers who was signed in.
	g2, _, err := New(dir, "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range two.Jar.Cookies(req.URL) {
		if !g2.store.IsSession(c.Value) {
			t.Error("a restart signed everyone out")
		}
	}
}

func TestALinkSignsInOnceAndNotForLong(t *testing.T) {
	dir := t.TempDir()
	g, _, err := New(dir, "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if g.store.useLink("") || g.store.useLink("anything") {
		t.Fatal("a link nobody made")
	}
	code, err := NewLink(dir)
	if err != nil {
		t.Fatal(err)
	}
	if g.store.useLink("wrong") {
		t.Fatal("a wrong code works")
	}
	var in atomic.Int32
	var wg sync.WaitGroup
	for range 20 { // all at once
		wg.Go(func() {
			if g.store.useLink(code) {
				in.Add(1)
			}
		})
	}
	wg.Wait()
	if in.Load() != 1 {
		t.Errorf("one link signed in %d times", in.Load())
	}
	code, _ = NewLink(dir)
	old := time.Now().Add(-2 * linkFor)
	os.Chtimes(linkFile(dir), old, old)
	if g.store.useLink(code) {
		t.Error("a link from two minutes ago works")
	}
}

// Browsers send a cookie to every port of a host, so two gateways on one machine must not write over each other's.
func TestTwoGatewaysInOneBrowser(t *testing.T) {
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar}
	call := func(y *yard, method, path, body string) int {
		req, _ := http.NewRequest(method, y.url+path, strings.NewReader(body))
		req.Header.Set("Origin", y.url)
		res, err := browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	one, two := newYard(t), newYard(t)
	for _, y := range []*yard{one, two} {
		if code := call(y, "POST", "/api/session", `{"key":"`+y.own.Admin+`"}`); code != 204 {
			t.Fatal(code)
		}
	}
	if a, b := call(one, "GET", "/api/limits", ""), call(two, "GET", "/api/limits", ""); a != 200 || b != 200 {
		t.Fatal("signing in to one signed out of the other: ", a, b)
	}
	call(two, "DELETE", "/api/session", "")
	if a, b := call(one, "GET", "/api/limits", ""), call(two, "GET", "/api/limits", ""); a != 200 || b != 401 {
		t.Fatal("signing out of one: ", a, b)
	}
}

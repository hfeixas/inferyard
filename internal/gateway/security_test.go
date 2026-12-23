package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/trust"
)

func (y *yard) admin() []string { return []string{"Authorization", "Bearer " + y.own.Admin} }

func (y *yard) online(name string) bool {
	for _, m := range y.g.fleet.view() {
		if m.ID == name {
			return m.Online
		}
	}
	return false
}

func within(t *testing.T, limit time.Duration, what string, ok func() bool) {
	t.Helper()
	for began := time.Now(); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Since(began) > limit {
			t.Fatalf("not within %v: %s", limit, what)
		}
	}
}

func TestARemovedMachineIsRefusedWhileOthersStay(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.engine("lost", []string{"m"}, 4, func(w http.ResponseWriter, r *http.Request) {
		sse(w, hello)
		<-r.Context().Done()
	})
	y.engine("kept", []string{"other"}, 4, spends(10, 0, 5, 0))

	// It is cut off in the middle of an answer.
	req, _ := http.NewRequest("POST", y.url+"/v1/chat/completions", strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"x"}]}`))
	req.Header.Set("Authorization", "Bearer "+y.key)
	answer, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer answer.Body.Close()
	words := bufio.NewReader(answer.Body)
	if first, _ := words.ReadString('\n'); !strings.HasPrefix(first, "data:") {
		t.Fatal(first)
	}
	ended := make(chan string, 1)
	go func() {
		rest, _ := io.ReadAll(words)
		ended <- string(rest)
	}()
	if res, body := y.send("DELETE", "/api/machines/lost", "", y.admin()...); res.StatusCode != 204 {
		t.Fatal(res.StatusCode, body)
	}
	select {
	case body := <-ended:
		if !strings.Contains(body, "The model stopped in the middle of its answer.") {
			t.Error(body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("an answer from a removed machine went on")
	}

	// Its agent is still running, with its own key and the join key it came with. Neither works any more.
	for began := time.Now(); time.Since(began) < 9*time.Second; time.Sleep(50 * time.Millisecond) {
		if y.online("lost") || len(y.g.store.Machines()) != 1 {
			t.Fatal("it came back by itself")
		}
		if !y.online("kept") {
			t.Fatal("another machine went with it")
		}
	}
	if res, body := y.post("/v1/chat/completions", strings.Replace(ask, `"m"`, `"other"`, 1)); res.StatusCode != 200 {
		t.Fatal(body)
	}

	// With a new join key it may return, under its old id.
	_, body := y.send("POST", "/api/join", "", y.admin()...)
	var made struct{ Key string }
	json.Unmarshal([]byte(body), &made)
	y.own.Join = made.Key
	y.engine("lost", []string{"m"}, 4, spends(10, 0, 5, 0))
	if !y.online("lost") || !y.online("kept") {
		t.Fatal("a machine with a new join key wasn't let in")
	}
}

func TestAMachineCannotSpeakForAnother(t *testing.T) {
	y := newYard(t)
	y.engine("victim", []string{"m"}, 4, spends(10, 0, 5, 0))
	invite, _, _ := strings.Cut(y.own.Join, ".")
	call := func(path, key, machine, body string, more ...string) (int, string) {
		res, said := y.send("POST", path, body, append([]string{"Authorization", "Bearer " + key, "X-Machine", machine}, more...)...)
		return res.StatusCode, said
	}
	mine := trust.MachineKey("thief", "x")
	if code, said := call("/agent/join", invite, "", `{"id":"thief","key":"`+mine+`"}`); code != 200 {
		t.Fatal(code, said)
	}
	for _, c := range []struct {
		what, path, key, machine, body string
		want                           int
	}{
		{"joins under its id", "/agent/join", invite, "", `{"id":"victim","key":"` + mine + `"}`, 409},
		{"reports as it", "/agent/report", mine, "victim", `{"id":"victim"}`, 401},
		{"reports as itself, naming it", "/agent/report", mine, "thief", `{"id":"victim"}`, 400},
		{"reports with the join key alone", "/agent/report", invite, "victim", `{"id":"victim"}`, 401},
		{"takes its requests", "/agent/tunnel", mine, "victim", "", 401},
		{"takes its requests with the join key", "/agent/tunnel", invite, "victim", "", 401},
		{"uses a tool's key as a machine", "/agent/report", y.key, "victim", `{"id":"victim"}`, 401},
	} {
		if code, said := call(c.path, c.key, c.machine, c.body, "Upgrade", "inferyard-tunnel/1", "Connection", "Upgrade"); code != c.want {
			t.Errorf("%s: %d %s", c.what, code, said)
		}
	}
	// And a machine's key opens nothing else.
	for _, path := range []string{"/v1/models", "/api/fleet", "/api/keys"} {
		if res, _ := y.send("GET", path, "", "Authorization", "Bearer "+mine); res.StatusCode != 401 {
			t.Errorf("a machine's key reads %s", path)
		}
	}
	if res, body := y.post("/v1/chat/completions", ask); res.StatusCode != 200 || res.Header.Get("X-Inferyard-Machine") != "victim" {
		t.Fatal(body)
	}
}

// Everything said to a listener, by whoever connects.
func ear(t *testing.T, answer string) (at string, heard func() string) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var all bytes.Buffer
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 4096)
				for {
					n, err := c.Read(buf)
					mu.Lock()
					all.Write(buf[:n])
					mu.Unlock()
					if err != nil {
						return
					}
					io.WriteString(c, answer)
				}
			}()
		}
	}()
	return "http://" + l.Addr().String(), func() string { mu.Lock(); defer mu.Unlock(); return all.String() }
}

func TestAnAgentRefusesAGatewayItDoesNotKnow(t *testing.T) {
	t.Parallel()
	mine, other := newYard(t), newYard(t)
	other.g.store.s.Join = hash("iy_join_x") // it would take any key it was shown, if it could
	plain, heard := ear(t, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}")
	names := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("an agent spoke to a stranger with a certificate")
	}))
	names.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	names.StartTLS()
	defer names.Close()
	for what, at := range map[string]string{"another gateway": other.url, "a program that listens in": plain, "https with a certificate nobody vouches for": names.URL} {
		var log bytes.Buffer
		ctx, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		u, _ := url.Parse(at)
		agent.New(agent.Options{Gateway: u, Token: mine.own.Join, ID: "box", Name: "box", Log: slog.New(slog.NewTextHandler(&log, nil)),
			Find: func(context.Context, detect.Options) ([]detect.Server, error) { return nil, nil }}).Run(ctx)
		stop()
		want := trust.ErrStranger.Error()
		if at == plain {
			want = "what answers there speaks only plain HTTP"
		}
		if !strings.Contains(log.String(), want) {
			t.Errorf("%s: the log says %s", what, log.String())
		}
	}
	if len(other.g.store.Machines()) != 0 {
		t.Error("it joined a gateway its key isn't from")
	}
	// An agent that really runs on this machine may look at the port too, and ask it which models it has.
	if h := heard(); !strings.Contains(h, "\x16\x03") || strings.Contains(h, "iy_") || strings.Contains(h, "/agent/") || strings.Contains(h, "X-Machine") {
		t.Errorf("a listener heard %q", h)
	}

	// Without the part of the key that says whose it is, it doesn't even try.
	secret, _, _ := strings.Cut(mine.own.Join, ".")
	u, _ := url.Parse(mine.url)
	if err := agent.New(agent.Options{Gateway: u, Token: secret, ID: "box", Log: slog.New(slog.DiscardHandler)}).Run(t.Context()); err == nil || !strings.Contains(err.Error(), "copy all of it") {
		t.Error(err)
	}
}

func TestDifferentWrongKeysAreSlowed(t *testing.T) {
	y := newYard(t)
	h := y.g.Handler()
	var clock sync.Mutex
	at := time.Now()
	y.g.doors.now = func() time.Time { clock.Lock(); defer clock.Unlock(); return at }
	pass := func(d time.Duration) { clock.Lock(); at = at.Add(d); clock.Unlock() }
	try := func(from, method, path, key, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = net.JoinHostPort(from, "1234")
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := try("10.0.0.1", "GET", "/v1/models", y.key, ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	// A tool with an old key, asking again and again, slows down nobody.
	for range 100 {
		if w := try("10.0.0.1", "GET", "/v1/models", "sk-old", ""); w.Code != 401 {
			t.Fatal(w.Code)
		}
	}
	// A guesser gets ten tries, then ever fewer.
	looked, asked := 0, 0
	for range 3600 { // an hour, one try a second, at every door in turn
		path, body, key := []string{"/v1/models", "/api/fleet", "/agent/join", "/api/session"}[asked%4], "", "iy_guess_"+strconv.Itoa(asked)
		method := map[bool]string{true: "GET", false: "POST"}[asked%4 < 2]
		if path == "/api/session" {
			body, key = `{"key":"`+key+`"}`, ""
		}
		w := try("10.0.0.1", method, path, key, body)
		if w.Code == 401 {
			looked++
		} else if wait, _ := strconv.Atoi(w.Header().Get("Retry-After")); w.Code != 429 || wait < 1 || wait > 61 || !strings.Contains(w.Body.String(), "Too many different wrong keys came from this address.") {
			t.Fatal(w.Code, w.Header(), w.Body)
		}
		asked++
		pass(time.Second)
	}
	if looked < 60 || looked > 80 {
		t.Errorf("%d of %d guesses in an hour were looked at", looked, asked)
	}
	// Meanwhile a key that has worked from there still does, a right one that is new there waits, and other addresses don't.
	_, fresh, _ := y.g.store.AddKey("new", Limits{})
	try("10.0.0.1", "GET", "/v1/models", "iy_one_more", "")
	if w := try("10.0.0.1", "GET", "/v1/models", y.key, ""); w.Code != 200 {
		t.Error("a good tool was locked out by a bad one beside it")
	}
	if w := try("10.0.0.1", "GET", "/v1/models", fresh, ""); w.Code != 429 {
		t.Error("a right guess was answered while guesses are being slowed", w.Code)
	}
	for _, path := range []string{"/rerank", "/v2/rerank", "/v1/audio/speech"} { // every address a key opens
		if w := try("10.0.0.1", "POST", path, "iy_yet_another", "{}"); w.Code != 429 {
			t.Error("guesses aren't slowed at", path, w.Code)
		}
	}
	if w := try("10.0.0.2", "GET", "/v1/models", fresh, ""); w.Code != 200 {
		t.Error("one address slowed another", w.Code)
	}
	if w := try("10.0.0.1", "GET", "/", "", ""); w.Code != 200 {
		t.Error("the page itself didn't open", w.Code)
	}
	pass(61 * time.Second)
	if w := try("10.0.0.1", "GET", "/v1/models", fresh, ""); w.Code != 200 {
		t.Error("it is still closed after its wait", w.Code)
	}
	// One IPv6 host can use any address of its network.
	for i := range 11 {
		try("2001:db8:0:1::"+strconv.Itoa(i+1), "GET", "/v1/models", "iy_six_"+strconv.Itoa(i), "")
	}
	if w := try("2001:db8:0:1::ffff", "GET", "/v1/models", "iy_six_more", ""); w.Code != 429 {
		t.Error("another address of the same host was let through", w.Code)
	}
}

func TestHTTPSAndPlainOnOnePort(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	dir := t.TempDir()
	mine, err := trust.Load(dir) // stands for a certificate of the user's own
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "identity.pem"))
	file := filepath.Join(dir, "own.pem")
	os.WriteFile(file, data, 0o600)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	over := make(chan error, 1)
	go func() { over <- y.g.Serve(ctx, l, &Files{Cert: file, Key: file}) }()
	at := l.Addr().String()

	trusted := x509.NewCertPool()
	trusted.AddCert(mine.Certificate.Leaf)
	browser := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: trusted, ServerName: "inferyard"}, ForceAttemptHTTP2: true}}
	res, err := browser.Post("https://"+at+"/api/session", "application/json", strings.NewReader(`{"key":"`+y.own.Admin+`"}`))
	if err != nil || res.StatusCode != 204 || !res.Cookies()[0].Secure || res.ProtoMajor != 2 {
		t.Fatal("a browser on https: ", err, res)
	}
	if res, err = http.Get("http://" + at + "/health"); err != nil || res.StatusCode != 200 {
		t.Fatal("plain http on this machine: ", err)
	}
	// An agent is shown the gateway's own certificate, whatever browsers get.
	u, _ := url.Parse("http://" + at)
	go agent.New(agent.Options{Gateway: u, Token: y.own.Join, ID: "box", Name: "box", Log: slog.New(slog.DiscardHandler),
		Find: func(context.Context, detect.Options) ([]detect.Server, error) { return nil, nil }}).Run(t.Context())
	within(t, 3*time.Second, "the agent joined", func() bool { return y.online("box") })

	// Something that connects and says nothing holds up nobody.
	for range 20 {
		c, err := net.Dial("tcp", at)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	quick := &http.Client{Timeout: time.Second}
	if res, err = quick.Get("http://" + at + "/health"); err != nil {
		t.Fatal(err)
	}

	// An open page doesn't keep the gateway from stopping.
	req, _ := http.NewRequest("GET", "http://"+at+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+y.key)
	if res, err = http.DefaultClient.Do(req); err != nil || res.StatusCode != 200 {
		t.Fatal(err)
	}
	stop()
	select {
	case err := <-over:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		t.Error("it didn't stop")
	}
}

func TestOtherMachinesMustUseHTTPSWhenItIsThere(t *testing.T) {
	h := secureOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, c := range []struct {
		from, method, forwarded string
		secure                  bool
		want                    int
	}{{"127.0.0.1:9", "POST", "", false, 204}, {"10.0.0.9:9", "GET", "", false, 307}, {"10.0.0.9:9", "POST", "", false, 403}, {"10.0.0.9:9", "POST", "", true, 204}, {"10.0.0.9:9", "POST", "https", false, 204}, {"10.0.0.9:9", "GET", "https", false, 204}, {"10.0.0.9:9", "POST", "http", false, 403}} {
		r := httptest.NewRequest(c.method, "http://yard:4141/v1/models?a=b", nil)
		r.RemoteAddr = c.from
		if c.forwarded != "" {
			r.Header.Set("X-Forwarded-Proto", c.forwarded)
		}
		if c.secure {
			r.TLS = &tls.ConnectionState{}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want || (c.want == 307 && w.Header().Get("Location") != "https://yard:4141/v1/models?a=b") {
			t.Errorf("%+v: %d %s", c, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestANewAdminKeyEndsTheOldOne(t *testing.T) {
	y := newYard(t)
	mine, _ := y.g.store.NewSession()
	stolen, _ := y.g.store.NewSession()
	with := func(session, method, path string) (int, string) {
		req, _ := http.NewRequest(method, y.url+path, nil)
		req.AddCookie(&http.Cookie{Name: y.g.cookie(), Value: session})
		req.Header.Set("Origin", y.url)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	if code, _ := with(stolen, "GET", "/api/keys"); code != 200 {
		t.Fatal(code)
	}
	code, body := with(mine, "POST", "/api/admin")
	var made struct{ Key string }
	json.Unmarshal([]byte(body), &made)
	if code != 200 || made.Key == "" {
		t.Fatal(code, body)
	}
	if code, _ = with(mine, "GET", "/api/keys"); code != 200 {
		t.Error("the browser that made it was signed out")
	}
	if code, _ = with(stolen, "GET", "/api/keys"); code != 401 {
		t.Error("another browser is still signed in")
	}
	if res, _ := y.send("GET", "/api/keys", "", y.admin()...); res.StatusCode != 401 {
		t.Error("the old key still works")
	}
	if res, _ := y.send("GET", "/api/keys", "", "Authorization", "Bearer "+made.Key); res.StatusCode != 200 {
		t.Error("the new key doesn't work")
	}
	again, _ := y.g.store.NewSession()
	if code, _ = with(mine, "DELETE", "/api/sessions"); code != 204 {
		t.Error(code)
	}
	if code, _ = with(again, "GET", "/api/keys"); code != 401 {
		t.Error("signing out everywhere else left one")
	}
}

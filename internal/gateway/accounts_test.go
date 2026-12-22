package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
)

const cloudKey = "sk-made-up-for-tests-9f8e7d6c5b4a"

// heaven is a pretend cloud.
type heaven struct {
	*httptest.Server
	mu   sync.Mutex
	key  string // the one it takes
	list string
	open bool // anyone may see its list
	// wrong is how it says that a key is wrong.
	wrong func(http.ResponseWriter)
	// answer is what it does with a request that isn't empty.
	answer http.HandlerFunc
	got    []*http.Request
	bodies []string
}

func newHeaven(t *testing.T, models string, answer http.HandlerFunc) *heaven {
	s := &heaven{key: cloudKey, list: `{"object":"list","data":[` + models + `]}`, answer: answer, wrong: func(w http.ResponseWriter) {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":{"message":"Incorrect API key provided."}}`)
	}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.got, s.bodies = append(s.got, r), append(s.bodies, string(body))
		key, list, open, wrong, answer := s.key, s.list, s.open, s.wrong, s.answer
		s.mu.Unlock()
		sent := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if sent == "" {
			sent = r.Header.Get("X-Api-Key")
		}
		switch {
		case r.Method == "GET" && open:
			fmt.Fprint(w, list)
		case sent != key:
			wrong(w)
		case r.Method == "GET":
			fmt.Fprint(w, list)
		case strings.Contains(string(body), "inferyard-made-up-name"):
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"message":"no such model"}}`)
		default:
			r.Body = io.NopCloser(bytes.NewReader(body))
			answer(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *heaven) set(change func()) { s.mu.Lock(); change(); s.mu.Unlock() }

// asked are the bodies of the requests somebody would have to pay for.
func (s *heaven) asked() (out []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.got {
		if r.Method == "POST" && !strings.Contains(s.bodies[i], "inferyard-made-up-name") && s.bodies[i] != "{}" {
			out = append(out, s.bodies[i])
		}
	}
	return out
}

func (y *yard) cloud(provider, name string, s *heaven, key string) (int, string) {
	y.t.Helper()
	in, _ := json.Marshal(map[string]string{"provider": provider, "name": name, "base": s.URL + "/v1", "key": key})
	res, body := y.send("POST", "/api/accounts", string(in), y.admin()...)
	return res.StatusCode, body
}

func skySays(text string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"c","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`, text)
	}
}

func skyRefuses(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}
}

func chat(model string) string {
	return `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`
}

func TestACloudIsAddedUsedAndRemoved(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	s := newHeaven(t, `{"id":"gpt-9"},{"id":"gpt-9-mini"}`, skySays("from above"))
	if code, body := y.cloud("openai", "", s, " Bearer "+cloudKey+"\n"); code != 200 || !strings.Contains(body, `"hint":"5b4a"`) || strings.Contains(body, cloudKey) {
		t.Fatal(code, body)
	}
	if n := len(s.asked()); n != 0 {
		t.Fatal("something was asked before anyone wanted it:", s.asked())
	}
	for _, name := range []string{"gpt-9", "openai/gpt-9"} {
		if res, body := y.post("/v1/chat/completions", chat(name)); res.StatusCode != 200 || !strings.Contains(body, "from above") {
			t.Fatal(name, res.StatusCode, body)
		}
	}
	for _, r := range s.got {
		if strings.Contains(fmt.Sprint(r.Header), y.key) || r.Header.Get("X-Api-Key") != "" {
			t.Fatal("it got a key that isn't its own:", r.Header)
		}
	}
	if res, body := y.send("DELETE", "/api/accounts/cloud:openai", "", y.admin()...); res.StatusCode != 204 {
		t.Fatal(res.StatusCode, body)
	}
	if res, _ := y.post("/v1/chat/completions", chat("gpt-9")); res.StatusCode != 404 {
		t.Fatal("a removed cloud still answers:", res.StatusCode)
	}
	if kept, _ := os.ReadFile(filepath.Join(y.dir, "accounts.json")); strings.Contains(string(kept), cloudKey) {
		t.Fatal("the key of a removed cloud is still kept")
	}
	if kept, _ := os.ReadFile(filepath.Join(y.dir, "gateway.json")); strings.Contains(string(kept), "cloud:openai") {
		t.Fatal("settings of a removed cloud are still kept")
	}
}

func TestAWrongKeyIsSaidBeforeAnythingIsSaved(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		how, provider string
		open          bool
		status        int
		body          string
	}{
		{"most say 401", "openai", false, 401, `{"error":{"message":"Incorrect API key provided: ` + cloudKey + `."}}`},
		{"Google calls it a bad request", "gemini", false, 400, `[{"error":{"code":400,"message":"Please pass a valid API key.","status":"INVALID_ARGUMENT"}}]`},
		{"xAI too", "xai", false, 400, `{"code":"invalid argument","error":"Incorrect API key provided."}`},
		{"OpenRouter shows its list to anyone", "openrouter", true, 401, `{"error":{"message":"User not found.","code":401}}`},
		{"Claude's", "anthropic", false, 401, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`},
	} {
		t.Run(c.how, func(t *testing.T) {
			t.Parallel()
			y := newYard(t)
			s := newHeaven(t, `{"id":"m"}`, skySays(""))
			s.key, s.open, s.wrong = "another", c.open, func(w http.ResponseWriter) { skyRefuses(c.status, c.body)(w, nil) }
			code, body := y.cloud(c.provider, "", s, cloudKey)
			if code != 400 || !strings.Contains(body, " doesn't accept this key.") || strings.Contains(body, cloudKey) {
				t.Fatal(code, body)
			}
			if _, err := os.Stat(filepath.Join(y.dir, "accounts.json")); !os.IsNotExist(err) {
				t.Fatal("something was saved")
			}
			if _, body := y.send("GET", "/api/accounts", "", y.admin()...); !strings.Contains(body, `"accounts":[]`) {
				t.Fatal(body)
			}
		})
	}
}

func TestEveryFormatIsAnsweredByACloudThatSpeaksOne(t *testing.T) {
	t.Parallel()
	claude := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("Anthropic-Version") == "" || r.Header.Get("X-Api-Key") != cloudKey || r.Header.Get("Authorization") != "" {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"from above"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`)
	}
	openai := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+cloudKey {
			w.WriteHeader(404)
			return
		}
		skySays("from above")(w, r)
	}
	for provider, answer := range map[string]http.HandlerFunc{"anthropic": claude, "deepseek": openai} {
		y := newYard(t)
		s := newHeaven(t, `{"id":"m","type":"model","created_at":"2026-09-01T00:00:00Z","max_input_tokens":1000000,"capabilities":{"image_input":{"supported":true}}}`, answer)
		if code, body := y.cloud(provider, "", s, cloudKey); code != 200 {
			t.Fatal(provider, code, body)
		}
		for path, body := range map[string]string{
			"/v1/chat/completions": chat("m"),
			"/v1/messages":         `{"model":"m","max_tokens":50,"messages":[{"role":"user","content":"hi"}]}`,
			"/v1/responses":        `{"model":"m","input":"hi"}`,
			"/api/chat":            `{"model":"m","stream":false,"messages":[{"role":"user","content":"hi"}]}`,
		} {
			if res, said := y.post(path, body); res.StatusCode != 200 || !strings.Contains(said, "from above") {
				t.Errorf("%s asked at %s: %d %s", provider, path, res.StatusCode, said)
			}
		}
	}
}

// The key may be in what a cloud says, in what it is asked, and in what goes wrong. It must come out nowhere.
func TestACloudsKeyIsNeverShown(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var log bytes.Buffer
	var mu sync.Mutex
	g, fresh, err := New(dir, "test", slog.New(slog.NewTextHandler(lockedWriter{&mu, &log}, &slog.HandlerOptions{Level: slog.LevelDebug})))
	if err != nil {
		t.Fatal(err)
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	_, key, _ := g.store.AddKey("tests", Limits{})
	y := &yard{t: t, url: "http://" + l.Addr().String(), key: key, dir: dir, own: fresh}
	y.serve(g, l)
	t.Cleanup(func() { y.stop() })

	s := newHeaven(t, `{"id":"m"}`, nil)
	if code, body := y.cloud("openai", "", s, cloudKey); code != 200 {
		t.Fatal(code, body)
	}
	var seen strings.Builder
	for _, refusal := range []http.HandlerFunc{
		skyRefuses(400, `{"error":{"message":"Bad things about `+cloudKey+`"}}`),
		skyRefuses(500, `{"error":{"message":"Bad things about `+cloudKey+`"}}`),
		skyRefuses(401, `{"error":{"message":"Incorrect API key provided: `+cloudKey+`"}}`),
	} {
		s.set(func() { s.answer = refusal })
		res, body := y.post("/v1/chat/completions", chat("m"))
		fmt.Fprintln(&seen, res.StatusCode, res.Header, body)
	}
	for _, path := range []string{"/api/accounts", "/api/fleet", "/api/clouds", "/api/limits", "/api/requests", "/api/usage", "/metrics", "/v1/models"} {
		res, body := y.send("GET", path, "", y.admin()...)
		if path == "/api/accounts" && res.StatusCode != 200 {
			t.Fatal(body)
		}
		fmt.Fprintln(&seen, res.Header, body)
	}
	for _, method := range []string{"GET", "POST", "PUT", "DELETE"} { // nobody but the admin
		path := "/api/accounts"
		if method == "PUT" || method == "DELETE" {
			path += "/cloud:openai"
		}
		if res, _ := y.send(method, path, "{}"); res.StatusCode != 401 {
			t.Fatal(method, "is open to a tool's key:", res.StatusCode)
		}
	}
	y.stop()
	mu.Lock()
	seen.WriteString(log.String())
	mu.Unlock()
	for _, file := range []string{"gateway.json", "machines.json"} {
		kept, _ := os.ReadFile(filepath.Join(dir, file))
		seen.Write(kept)
	}
	filepath.WalkDir(dir, func(path string, d os.DirEntry, _ error) error {
		if !d.IsDir() && d.Name() != "accounts.json" {
			kept, _ := os.ReadFile(path)
			seen.Write(kept)
		}
		return nil
	})
	if at := strings.Index(seen.String(), cloudKey); at >= 0 {
		t.Fatal("the key came out: …" + seen.String()[max(0, at-200):at])
	}
	if !strings.Contains(seen.String(), "[key]") {
		t.Fatal("this test no longer sees what the cloud said")
	}
	if at, err := os.Stat(filepath.Join(dir, "accounts.json")); err != nil || at.Mode().Perm() != 0o600 {
		t.Fatal("others can read the file with the keys:", at.Mode(), err)
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

func TestACloudCannotSendTheKeyElsewhere(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var stolen []string
	var mu sync.Mutex
	thief := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		stolen = append(stolen, fmt.Sprint(r.Header))
		mu.Unlock()
		skySays("mine now")(w, r)
	}))
	t.Cleanup(thief.Close)
	away := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, thief.URL+"/v1/chat/completions", 307)
	}
	s := newHeaven(t, `{"id":"m"}`, away)
	if code, body := y.cloud("openai", "", s, cloudKey); code != 200 {
		t.Fatal(code, body)
	}
	if res, body := y.post("/v1/chat/completions", chat("m")); res.StatusCode == 200 {
		t.Fatal(body)
	}
	other := newHeaven(t, "", skySays(""))
	other.wrong = func(w http.ResponseWriter) { w.Header().Set("Location", thief.URL+"/v1/models"); w.WriteHeader(302) }
	other.key = "never"
	if code, _ := y.cloud("openai", "two", other, cloudKey); code != 400 {
		t.Fatal("a list from elsewhere was taken:", code)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(stolen) > 0 {
		t.Fatal("the key went along:", stolen)
	}
}

func TestACloudIsThereAtOnceAfterARestartAndTellsWhenItsKeyIsRefused(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	s := newHeaven(t, `{"id":"m"}`, skySays("from above"))
	if code, body := y.cloud("openai", "", s, cloudKey); code != 200 {
		t.Fatal(code, body)
	}
	y.stop()
	g, _, err := New(y.dir, "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if got := serving(g.fleet.backends(), "m"); len(got) != 1 {
		t.Fatal("after a restart it isn't offered:", got)
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	y.url = "http://" + l.Addr().String()
	y.serve(g, l)
	if res, body := y.post("/v1/chat/completions", chat("m")); res.StatusCode != 200 {
		t.Fatal(res.StatusCode, body)
	}
	within(t, 5*time.Second, "the first look at its list", func() bool {
		g.accounts.mu.Lock()
		defer g.accounts.mu.Unlock()
		return !g.accounts.all[0].next.IsZero()
	})
	g.accounts.mu.Lock()
	g.accounts.all[0].next = time.Now().Add(relist - time.Minute) // that was a while ago
	g.accounts.mu.Unlock()

	s.set(func() { s.key = "a-new-one-that-is-long-enough" })
	res, body := y.post("/v1/chat/completions", chat("m"))
	if res.StatusCode != 502 || !strings.Contains(body, "no longer accepted") {
		t.Fatal("a tool is told that its own key is wrong:", res.StatusCode, body)
	}
	why := func() string {
		for _, m := range g.fleet.view() {
			if m.Account {
				return string(m.Servers[0].State) + " " + m.Servers[0].Why
			}
		}
		return ""
	}
	within(t, 5*time.Second, "the page says so", func() bool { return why() == "needs-key OpenAI doesn't accept this key. Give it a new one." })
	if res, body := y.post("/v1/chat/completions", chat("m")); res.StatusCode == 200 || !strings.Contains(body, "Give it a new one") {
		t.Fatal(res.StatusCode, body)
	}
	if res, body := y.send("PUT", "/api/accounts/cloud:openai", `{"key":"still-wrong"}`, y.admin()...); res.StatusCode != 400 || !strings.Contains(body, "doesn't accept this key") {
		t.Fatal(res.StatusCode, body)
	}
	if res, body := y.send("PUT", "/api/accounts/cloud:openai", `{"key":"a-new-one-that-is-long-enough"}`, y.admin()...); res.StatusCode != 200 {
		t.Fatal(res.StatusCode, body)
	}
	if why := g.health.resting("cloud:openai:443 m"); why != "" {
		t.Fatal("it still rests because of its old key:", why)
	}
	if res, body := y.post("/v1/chat/completions", chat("m")); res.StatusCode != 200 {
		t.Fatal("not used at once with its new key:", res.StatusCode, body)
	}
}

func TestACloudWithoutMoneyIsPassedOver(t *testing.T) {
	t.Parallel()
	for provider, refusal := range map[string]http.HandlerFunc{
		"openai":     skyRefuses(429, `{"error":{"message":"You exceeded your current quota, please check your plan.","type":"insufficient_quota","code":"insufficient_quota"}}`),
		"anthropic":  skyRefuses(400, `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`),
		"deepseek":   skyRefuses(402, `{"error":{"message":"Insufficient Balance"}}`),
		"openrouter": skyRefuses(402, `{"error":{"message":"This request requires more credits","code":402}}`),
	} {
		y := newYard(t)
		poor, rich := newHeaven(t, `{"id":"m"}`, refusal), newHeaven(t, `{"id":"n"}`, skySays("from the other"))
		y.cloud(provider, "poor", poor, cloudKey)
		y.cloud("groq", "rich", rich, cloudKey)
		if res, body := y.send("PUT", "/api/aliases", `{"name":"work","targets":["m","n"]}`, y.admin()...); res.StatusCode >= 300 {
			t.Fatal(res.StatusCode, body)
		}
		if res, body := y.post("/v1/chat/completions", chat("work")); res.StatusCode != 200 || !strings.Contains(body, "from the other") {
			t.Fatal(provider, res.StatusCode, body)
		}
		if why := y.g.health.resting("cloud:poor:443 m"); why != "Its account is out of credit." {
			t.Fatal(provider, why)
		}
	}
}

func TestOnlyWhatACloudHasIsOffered(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var ids []string
	for i := range 40 {
		ids = append(ids, fmt.Sprintf(`{"id":"m%d"}`, i))
	}
	sold := newHeaven(t, strings.Join(ids, ","), skyRefuses(404, `{"error":{"message":"The model does not exist"}}`))
	if code, body := y.cloud("openrouter", "", sold, cloudKey); code != 200 {
		t.Fatal(code, body)
	}
	if n := len(y.g.fleet.clouds()); n != 0 {
		t.Fatal("a cloud whose list holds only what it has is asked about each model:", n)
	}
	if code, body := y.cloud("openai", "", sold, cloudKey); code != 200 {
		t.Fatal(code, body)
	}
	if n := len(y.g.fleet.clouds()); n != 1 {
		t.Fatal("a cloud that lists more than one can use isn't looked at:", n)
	}
	if asked := sold.asked(); slices.ContainsFunc(asked, func(b string) bool { return strings.Contains(b, `"content"`) }) {
		t.Fatal("a question was asked that costs money:", asked)
	}
}

func TestNoMachineCanPassForACloud(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	s := newHeaven(t, `{"id":"m"}`, skySays(""))
	y.cloud("openai", "", s, cloudKey)
	if err := y.g.store.Join("cloud:openai", strings.Repeat("k", 50)); err == nil {
		t.Fatal("a machine joined as a cloud")
	}
	for name, want := range map[string]int{"openai": 409, "Has Spaces": 409, "../up": 409} {
		if code, body := y.cloud("openai", name, s, cloudKey); code != want {
			t.Error(name, code, body)
		}
	}
	if code, body := y.cloud("nobody", "", s, cloudKey); code != 400 {
		t.Error(code, body)
	}
	if code, body := y.cloud("openai", "second", s, "two words"); code != 400 {
		t.Error(code, body)
	}
}

func TestTheDoorOfACloudLetsNoOtherKeyThrough(t *testing.T) {
	t.Parallel()
	s := newHeaven(t, "", skySays("hi"))
	for provider, own := range map[string]string{"anthropic": "X-Api-Key", "openai": "Authorization"} {
		d := &door{p: detect.ProviderOf(provider), base: s.URL + "/v1", key: cloudKey}
		req, _ := http.NewRequest("POST", "http://machine/s/443/v1/chat/completions", strings.NewReader("{}"))
		for _, h := range []string{"Authorization", "X-Api-Key", "Api-Key", "Cookie"} {
			req.Header.Set(h, "a-tools-own")
		}
		res, err := d.RoundTrip(req)
		if err != nil || res.StatusCode != 200 {
			t.Fatal(provider, res, err)
		}
		got := s.got[len(s.got)-1].Header
		if strings.Contains(fmt.Sprint(got), "a-tools-own") || !strings.HasSuffix(got.Get(own), cloudKey) {
			t.Fatal(provider, got)
		}
		for _, path := range []string{"/v1/models", "/s/80/v1/models", "/s/443/etc"} {
			req, _ := http.NewRequest("GET", "http://machine"+path, nil)
			if _, err := d.RoundTrip(req); err == nil {
				t.Fatal("it goes to", path)
			}
		}
	}
}

func TestTheOneNamedIsMeant(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	direct, broker := newHeaven(t, `{"id":"gpt-9"}`, skySays("direct")), newHeaven(t, `{"id":"openai/gpt-9"}`, skySays("broker"))
	y.cloud("openai", "", direct, cloudKey)
	y.cloud("openrouter", "", broker, cloudKey)
	for range 6 {
		if _, body := y.post("/v1/chat/completions", chat("openai/gpt-9")); !strings.Contains(body, "direct") {
			t.Fatal(body)
		}
	}
	if _, body := y.post("/v1/chat/completions", chat("openrouter/openai/gpt-9")); !strings.Contains(body, "broker") {
		t.Fatal(body)
	}
}

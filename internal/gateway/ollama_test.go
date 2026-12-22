package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOllamasAPI(t *testing.T) {
	y := newYard(t)
	was := quietFor
	quietFor = 50 * time.Millisecond
	defer func() { quietFor = was }()
	var asked atomic.Value
	y.engine("spark", []string{"real-model"}, 2, func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		asked.Store(r.URL.Path + " " + b)
		switch {
		case strings.Contains(b, "too long"):
			http.Error(w, `{"error":{"message":"This model's maximum context length is 10 tokens."}}`, 400)
		case r.URL.Path == "/v1/completions":
			sse(w, `{"choices":[{"text":"x):"}]}`, `{"choices":[{"text":"","finish_reason":"length"}]}`, "[DONE]")
		case strings.Contains(b, `"stream":true`):
			if strings.Contains(b, "slow") {
				time.Sleep(180 * time.Millisecond)
			}
			sse(w, hello, stop, used, "[DONE]")
		default:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":3}}`)
		}
	})
	y.made("b", "tei", "embedding", []string{"embeddings"}, []string{"bge-m3"}, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"object":"list","data":[{"index":1,"embedding":[0.3,0.4]},{"index":0,"embedding":[0.1,0.2]}],"usage":{"prompt_tokens":9,"total_tokens":9}}`)
	})
	y.g.store.SetAlias(Alias{Name: "coding", Targets: []string{"real-model"}})

	// The key is in the address, as for a tool that has only a field for that.
	at := y.url + "/key/" + y.key
	send := func(method, path, body string) (int, string, http.Header) {
		t.Helper()
		req, _ := http.NewRequest(method, at+path, strings.NewReader(body))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		got, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(got), res.Header
	}
	if code, got, _ := send("GET", "/", ""); code != 200 || got != "Ollama is running" {
		t.Error(code, got)
	}
	code, got, h := send("POST", "/api/chat", `{"model":"coding:latest","messages":[{"role":"user","content":"slow"}]}`)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	var last struct {
		Model string
		Done  bool
		In    int `json:"prompt_eval_count"`
		Out   int `json:"eval_count"`
	}
	json.Unmarshal([]byte(lines[len(lines)-1]), &last)
	if code != 200 || h.Get("Content-Type") != "application/x-ndjson" || !strings.Contains(got, `"content":"Hello"`) || !last.Done || last.In != 20 || last.Out != 3 || last.Model != "coding:latest" || len(lines) < 4 {
		t.Errorf("%d %v %s", code, h, got) // over two lines, as a waiting client is told we are still here
	}
	if a := asked.Load().(string); !strings.Contains(a, `"model":"real-model"`) {
		t.Error(a)
	}
	if r := y.last(); r.Asked != "coding" || r.Client != "tests" || r.In != 20 {
		t.Errorf("logged as %+v", r)
	}
	if code, got, _ = send("POST", "/api/generate", `{"model":"coding","prompt":"Hi","stream":false}`); code != 200 || !strings.Contains(got, `"response":"Hello"`) || !strings.Contains(got, `"done":true`) {
		t.Error(code, got)
	}
	if code, got, _ = send("POST", "/api/generate", `{"model":"coding","prompt":"def f(","raw":true}`); code != 200 || !strings.Contains(got, `"response":"x):"`) || !strings.Contains(got, `"done_reason":"length"`) || !strings.HasPrefix(asked.Load().(string), "/v1/completions ") {
		t.Error(code, got, asked.Load())
	}
	if code, got, _ = send("POST", "/api/generate", `{"model":"coding"}`); code != 200 || !strings.Contains(got, `"done_reason":"load"`) {
		t.Error(code, got)
	}
	if code, got, _ = send("POST", "/api/embed", `{"model":"bge-m3","input":["a","b"]}`); code != 200 || !strings.Contains(got, `"embeddings":[[0.1,0.2],[0.3,0.4]]`) || !strings.Contains(got, `"prompt_eval_count":9`) {
		t.Error(code, got)
	}
	if code, got, _ = send("POST", "/api/embeddings", `{"model":"bge-m3","prompt":"a"}`); code != 200 || got != `{"embedding":[0.1,0.2]}` {
		t.Error(code, got)
	}
	if code, got, _ = send("POST", "/api/chat", `{"model":"coding","messages":[{"role":"user","content":"too long"}]}`); code != 400 || got != `{"error":"This model's maximum context length is 10 tokens."}` {
		t.Error(code, got)
	}
	if code, got, _ = send("POST", "/api/chat", `{"model":"nobody","messages":[{"role":"user","content":"x"}]}`); code != 404 || !strings.HasPrefix(got, `{"error":"Nothing is serving`) {
		t.Error(code, got)
	}
	if code, got, _ = send("GET", "/api/tags", ""); code != 200 || !strings.Contains(got, `"name":"coding"`) || !strings.Contains(got, `"capabilities":["embedding"]`) {
		t.Error(code, got)
	}
	if code, got, _ = send("POST", "/api/show", `{"model":"coding:latest"}`); code != 200 || !strings.Contains(got, `"inferyard.context_length":1000`) || !strings.Contains(got, `"tools"`) {
		t.Error(code, got)
	}
	if code, got, _ = send("POST", "/api/pull", `{"model":"coding"}`); code != 400 || !strings.Contains(got, "gateway") {
		t.Error(code, got)
	}

	// A key in the address opens what a tool needs and nothing else, whoever's it is.
	admin := y.url + "/key/" + y.own.Admin
	for _, path := range []string{"/api/keys", "/api/fleet", "/api/usage", "/api/chat/../keys", "/agent/join", "/v1/../api/keys"} {
		req, _ := http.NewRequest("GET", admin+path, nil)
		if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 404 {
			t.Errorf("%s: %v %v", path, res.StatusCode, err)
		}
	}
	if res, err := http.Get(y.url + "/key/iy_wrong/api/tags"); err != nil || res.StatusCode != 401 {
		t.Error(res.StatusCode, err)
	}
	req, _ := http.NewRequest("GET", strings.Replace(y.url, "://", "://any:"+y.key+"@", 1)+"/api/tags", nil)
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 200 {
		t.Error("a key as the password in the address was refused", err)
	}
}

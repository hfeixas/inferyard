package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

// A server that speaks only Claude's API serves every tool: OpenAI's chat, Codex's Responses, Ollama's and Claude's own.
func TestAServerThatSpeaksOnlyClaudes(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var asked atomic.Value
	y.made("a", "", "chat", []string{"messages"}, []string{"claude-like"}, func(w http.ResponseWriter, r *http.Request) {
		said := body(r)
		asked.Store(said)
		if r.URL.Path != "/v1/messages" || r.Header.Get("Anthropic-Version") == "" {
			t.Errorf("asked %s with version %q", r.URL.Path, r.Header.Get("Anthropic-Version"))
		}
		switch {
		case strings.Contains(said, "too long"):
			w.WriteHeader(400)
			fmt.Fprint(w, `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 9 tokens > 8 maximum"}}`)
		case strings.Contains(said, `"stream":true`):
			w.Header().Set("Content-Type", "text/event-stream")
			for _, e := range []string{
				`{"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":20,"cache_read_input_tokens":80,"output_tokens":1}}}`,
				`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Reading"}}`,
				`{"type":"content_block_stop","index":0}`,
				`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_1","name":"read","input":{}}}`,
				`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"p\":1}"}}`,
				`{"type":"content_block_stop","index":1}`,
				`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`,
				`{"type":"message_stop"}`,
			} {
				fmt.Fprintf(w, "event: x\ndata: %s\n\n", e)
			}
		default:
			fmt.Fprint(w, `{"id":"msg_1","type":"message","content":[{"type":"text","text":"Hello"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`)
		}
	})

	const tools = `"tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object"}}}],`
	res, got := y.post("/v1/chat/completions", `{"model":"claude-like",`+tools+`"messages":[{"role":"system","content":"Brief."},{"role":"user","content":"Hi"}]}`)
	if res.StatusCode != 200 || !strings.Contains(got, `"content":"Hello"`) || !strings.Contains(got, `"prompt_tokens":3`) {
		t.Fatalf("%d %s", res.StatusCode, got)
	}
	if a := asked.Load().(string); !strings.Contains(a, `"system":[{`) || !strings.Contains(a, `"input_schema"`) {
		t.Errorf("asked %s", a)
	}
	if r := y.last(); r.In != 3 || r.Out != 2 || r.Status != 200 {
		t.Errorf("logged as %+v", r)
	}

	// Streamed, with the usage only when it is wanted, and a call whose id is made this answer's own and turned back.
	for _, wants := range []bool{true, false} {
		res, got = y.post("/v1/chat/completions", fmt.Sprintf(`{"model":"claude-like","stream":true,"stream_options":{"include_usage":%v},%s"messages":[{"role":"user","content":"Hi"}]}`, wants, tools))
		if res.StatusCode != 200 || !strings.Contains(got, `"content":"Reading"`) || !strings.Contains(got, `"finish_reason":"tool_calls"`) || !strings.HasSuffix(got, "data: [DONE]\n\n") || strings.Contains(got, `"prompt_tokens":100`) != wants || strings.Contains(got, "event:") {
			t.Fatalf("%d %s", res.StatusCode, got)
		}
		if r := y.last(); r.In != 100 || r.Cached != 80 || r.Out != 9 || !r.Tools || r.FirstMs == 0 {
			t.Errorf("logged as %+v", r)
		}
	}
	_, id, _ := strings.Cut(got, `"id":"call_1_iy`)
	id = "call_1_iy" + id[:10]
	y.post("/v1/chat/completions", fmt.Sprintf(`{"model":"claude-like","messages":[{"role":"user","content":"Hi"},{"role":"assistant","tool_calls":[{"id":%q,"type":"function","function":{"name":"read","arguments":"{}"}}]},{"role":"tool","tool_call_id":%q,"content":"x"}]}`, id, id))
	if a := asked.Load().(string); strings.Count(a, `"call_1"`) != 2 {
		t.Errorf("the ids went back as %s", a)
	}

	// Codex.
	res, got = y.post("/v1/responses", `{"model":"claude-like","stream":true,"input":"Hi","tools":[{"type":"function","name":"read","parameters":{"type":"object"}}]}`)
	if res.StatusCode != 200 || !strings.Contains(got, "event: response.completed") || !strings.Contains(got, `"type":"function_call"`) || !strings.Contains(got, `"input_tokens":100`) {
		t.Errorf("%d %s", res.StatusCode, got)
	}
	res, got = y.post("/v1/responses", `{"model":"claude-like","input":"Hi"}`)
	if res.StatusCode != 200 || !strings.Contains(got, `"text":"Hello"`) || !strings.Contains(got, `"object":"response"`) {
		t.Errorf("%d %s", res.StatusCode, got)
	}

	// A tool that knows only Ollama's.
	res, got = y.post("/api/chat", `{"model":"claude-like","messages":[{"role":"user","content":"Hi"}]}`)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	var end struct {
		Done bool
		In   int `json:"prompt_eval_count"`
	}
	json.Unmarshal([]byte(lines[len(lines)-1]), &end)
	if res.StatusCode != 200 || !strings.Contains(got, `"content":"Reading"`) || !end.Done || end.In != 100 {
		t.Errorf("%d %s", res.StatusCode, got)
	}

	// Its own words for a prompt that is too long start a tool's own recovery, in the tool's API.
	res, got = y.post("/v1/chat/completions", `{"model":"claude-like","messages":[{"role":"user","content":"too long"}]}`)
	if res.StatusCode != 400 || !strings.Contains(got, `"code":"context_length_exceeded"`) {
		t.Errorf("%d %s", res.StatusCode, got)
	}
	// What it can't do is said, and it is never asked.
	asked.Store("")
	res, got = y.post("/v1/chat/completions", `{"model":"claude-like","n":3,"messages":[{"role":"user","content":"Hi"}]}`)
	if res.StatusCode != 400 || !strings.Contains(got, "one answer") || asked.Load() != "" {
		t.Errorf("%d %s", res.StatusCode, got)
	}
}

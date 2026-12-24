package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hfeixas/inferyard/internal/detect"
)

func TestGeminiGenerateContent(t *testing.T) {
	y := newYard(t)
	y.shape = func(s *detect.Server) {
		s.Models[0].Reasoning = &detect.Reasoning{Supported: true, Efforts: []string{"none", "high"}}
	}
	var asked atomic.Value
	y.engine("spark", []string{"org/local:latest"}, 2, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.URL.RawQuery != "" || r.Header.Get("X-Goog-Api-Key") != "" || strings.Contains(r.Header.Get("Authorization"), y.key) {
			t.Error("unexpected API or Gemini credentials reached the server")
		}
		b := body(r)
		asked.Store(b)
		if strings.Contains(b, `"stream":true`) {
			sse(w,
				`{"choices":[{"delta":{"reasoning_content":"considering"}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"second","function":{"name":"lookup","arguments":"{\"q\":"}},{"index":0,"id":"first","function":{"name":"lookup","arguments":"{\"q\":"}}]}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}},{"index":1,"function":{"arguments":"2}"}}]},"finish_reason":"tool_calls"}]}`,
				used, "[DONE]")
			return
		}
		if strings.Contains(b, "too long") {
			http.Error(w, `{"error":{"message":"prompt is too long"}}`, 400)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Hello","reasoning_content":"hidden"},"finish_reason":"length"}],"usage":{"prompt_tokens":12,"completion_tokens":8,"completion_tokens_details":{"reasoning_tokens":3}}}`)
	})
	at := "/v1beta/models/org/local:latest:generateContent"
	const msg = `{"contents":[{"parts":[{"text":"Hello"}]}]}`
	for _, key := range []string{"", "invalid"} {
		if res, got := y.post(at, msg, "Authorization", "", "X-Goog-Api-Key", key); res.StatusCode != 401 || !strings.Contains(got, `"status":"UNAUTHENTICATED"`) {
			t.Errorf("unauthorized: %d %s", res.StatusCode, got)
		}
	}
	// A broader query-string key must not bypass the header key's model policy.
	_, limited, err := y.g.store.AddKey("limited", Limits{Models: []string{"other"}})
	if err != nil {
		t.Fatal(err)
	}
	if res, got := y.post(at+"?key="+y.key, msg, "Authorization", "", "X-Goog-Api-Key", limited); res.StatusCode != 403 || !strings.Contains(got, `"status":"PERMISSION_DENIED"`) {
		t.Errorf("model policy: %d %s", res.StatusCode, got)
	}
	res, got := y.post(at, `{
		"systemInstruction":{"role":"user","parts":[{"text":"Be brief"}]},
		"contents":[
			{"role":"user","parts":[{"text":"Look"},{"inlineData":{"mimeType":"image/png","data":"YWJj"}}]},
			{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"item_id":9007199254740993}}}]},
			{"role":"user","parts":[{"functionResponse":{"name":"lookup","response":{"result":"ok"}}}]}
		],
		"tools":[{"functionDeclarations":[{"name":"lookup","parameters":{"type":"OBJECT","properties":{"item_id":{"type":"INTEGER"}}}}]}],
		"generationConfig":{"thinkingConfig":{"thinkingBudget":0,"includeThoughts":true},"temperature":0,"maxOutputTokens":30,"topP":0.8,"stopSequences":["!"]}
	}`, "Authorization", "", "X-Goog-Api-Key", y.key)
	if res.StatusCode != 200 || strings.Contains(got, "hidden") || !strings.Contains(got, `"parts":[{"text":"Hello"}]`) || !strings.Contains(got, `"finishReason":"MAX_TOKENS"`) || !strings.Contains(got, `"candidatesTokenCount":5`) || !strings.Contains(got, `"thoughtsTokenCount":3`) || !strings.Contains(got, `"totalTokenCount":20`) {
		t.Fatalf("%d %s", res.StatusCode, got)
	}
	chat := asked.Load().(string)
	for _, want := range []string{`"model":"org/local:latest"`, `"role":"system"`, `"content":"Be brief"`, `"url":"data:image/png;base64,YWJj"`, `"arguments":"{\"item_id\":9007199254740993}"`, `"content":"{\"result\":\"ok\"}"`, `"item_id":{"type":"integer"}`, `"max_tokens":30`, `"temperature":0`, `"top_p":0.8`, `"stop":["!"]`, `"reasoning_effort":"none"`} {
		if !strings.Contains(chat, want) {
			t.Errorf("missing %s in %s", want, chat)
		}
	}
	var q struct {
		Messages []struct {
			Calls  []struct{ ID string } `json:"tool_calls"`
			Result string                `json:"tool_call_id"`
		}
	}
	if json.Unmarshal([]byte(chat), &q) != nil || len(q.Messages) != 4 || len(q.Messages[2].Calls) != 1 || q.Messages[3].Result == "" || q.Messages[2].Calls[0].ID != q.Messages[3].Result {
		t.Errorf("unpaired call and result: %s", chat)
	}
	if r := y.last(); r.Client != "tests" || r.Asked != "org/local:latest" || r.In != 12 || r.Out != 8 {
		t.Errorf("logged as %+v", r)
	}

	// A stream carries complete function calls, not Chat's interleaved argument fragments.
	res, got = y.post("/v1/models/org/local:latest:streamGenerateContent?alt=sse&key="+y.key, `{
		"contents":[{"parts":[{"text":"go"}]}],
		"tools":[{"functionDeclarations":[{"name":"lookup"}]}],
		"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH","includeThoughts":true}}
	}`, "Authorization", "")
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" || !strings.Contains(asked.Load().(string), `"reasoning_effort":"high"`) {
		t.Fatalf("stream: %d %s", res.StatusCode, got)
	}
	lines := strings.Split(strings.TrimSpace(got), "\n\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "data: ") || !strings.Contains(lines[0], `"thought":true`) || !strings.Contains(lines[0], `"text":"considering"`) {
		t.Fatalf("unexpected Gemini stream: %s", got)
	}
	var last struct {
		Candidates []struct {
			FinishReason string
			Content      struct {
				Parts []struct {
					FunctionCall struct {
						ID, Name string
						Args     struct{ Q int }
					}
				}
			}
		}
		UsageMetadata struct{ CachedContentTokenCount int }
	}
	data, ok := strings.CutPrefix(lines[1], "data: ")
	if !ok || json.Unmarshal([]byte(data), &last) != nil || len(last.Candidates) != 1 || last.Candidates[0].FinishReason != "STOP" || last.UsageMetadata.CachedContentTokenCount != 16 {
		t.Fatalf("bad final event: %s", lines[1])
	}
	parts := last.Candidates[0].Content.Parts
	if len(parts) != 2 || parts[0].FunctionCall.ID != "first" || parts[0].FunctionCall.Args.Q != 1 || parts[1].FunctionCall.ID != "second" || parts[1].FunctionCall.Args.Q != 2 || parts[0].FunctionCall.Name != "lookup" || parts[1].FunctionCall.Name != "lookup" {
		t.Errorf("unexpected function calls: %s", lines[1])
	}
	if r := y.last(); !r.Tools || r.In != 20 || r.Out != 3 {
		t.Errorf("logged stream as %+v", r)
	}

	// A bearer key uses the same route; an upstream rejection stays an HTTP error.
	res, got = y.post(at, strings.Replace(msg, "Hello", "too long", 1))
	if res.StatusCode != 400 || !strings.Contains(got, `"message":"prompt is too long"`) || !strings.Contains(got, `"status":"INVALID_ARGUMENT"`) {
		t.Error(res.StatusCode, got)
	}
}

package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hfeixas/inferyard/internal/detect"
)

// The refusals are Azure's own words, but for the last two: vLLM's kind of code, and what a server in Python says.
func TestWhatAServerRefuses(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		status int
		body   string
		field  string
		always bool
	}{
		{400, `{"error":{"message":"Unsupported value: 'temperature' does not support 0.2 with this model. Only the default (1) value is supported.","type":"invalid_request_error","param":"temperature","code":"unsupported_value"}}`, "temperature", false},
		{400, `{"error":{"message":"Unknown parameter: 'top_k'. Did you mean 'top_p'?","type":"invalid_request_error","param":"top_k","code":"unknown_parameter"}}`, "top_k", true},
		{400, `{"error":{"message":"Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead.","param":"max_tokens","code":"unsupported_parameter"}}`, "max_tokens", true},
		{400, `{"error":{"message":"Invalid 'temperature': decimal above maximum value. Expected a value <= 2, but got 7 instead.","param":"temperature","code":"decimal_above_max_value"}}`, "", false},
		{500, `{"error":{"message":"Unknown parameter: 'top_k'.","param":"top_k","code":"unknown_parameter"}}`, "", false},
		{400, `{"error":{"message":"Unsupported parameter: 'seed'","code":400}}`, "seed", true},
		{422, `{"detail":[{"type":"extra_forbidden","loc":["body","min_p"],"msg":"Extra inputs are not permitted"}]}`, "min_p", true},
	} {
		if field, always := refuses(c.status, []byte(c.body)); field != c.field || always != c.always {
			t.Errorf("%s says %q %v", c.body, field, always)
		}
	}
}

func TestASettingThatAModelRefuses(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var mu sync.Mutex
	var asked []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var top map[string]any
		json.Unmarshal(body, &top)
		mu.Lock()
		asked = append(asked, top)
		mu.Unlock()
		no := func(code, field string) {
			w.WriteHeader(400)
			fmt.Fprintf(w, `{"error":{"message":"No %s.","param":%q,"code":%q}}`, field, field, code)
		}
		effort, _ := top["reasoning_effort"].(string)
		switch {
		case top["model"] == "easy":
		case top["temperature"] != nil && top["temperature"] != 1.0:
			no("unsupported_value", "temperature")
			return
		case top["top_k"] != nil:
			no("unknown_parameter", "top_k")
			return
		case top["max_tokens"] != nil:
			no("unsupported_parameter", "max_tokens")
			return
		case effort == "huge":
			no("unsupported_value", "reasoning_effort")
			return
		case top["tools"] != nil:
			no("unsupported_parameter", "tools")
			return
		case top["stop"] != nil:
			no("unsupported_parameter", "stop")
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"<Hi>"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
	}))
	t.Cleanup(srv.Close)
	at, _ := strconv.Atoi(srv.URL[strings.LastIndexByte(srv.URL, ':')+1:])
	y.g.store.Share(place("mac", at), true)
	y.shape = func(s *detect.Server) {
		*s = detect.Server{Port: at, State: detect.Ready, Base: srv.URL, APIs: []string{"chat"}}
		for _, id := range []string{"fussy", "easy"} {
			s.Models = append(s.Models, detect.Model{ID: id, Loaded: true, Kind: "chat"})
		}
	}
	y.engine("mac", nil, 0, nil)
	y.shape = nil
	ask := func(model, more string) (int, http.Header, []map[string]any) {
		t.Helper()
		mu.Lock()
		asked = nil
		mu.Unlock()
		res, _ := y.send("POST", "/v1/chat/completions", `{"model":"`+model+`","messages":[{"role":"user","content":"a < b"}]`+more+`}`)
		mu.Lock()
		defer mu.Unlock()
		return res.StatusCode, res.Header, slices.Clone(asked)
	}
	const tool = `,"temperature":0.2,"top_k":20,"max_tokens":500,"reasoning_effort":"low"`
	status, head, got := ask("fussy", tool)
	if status != 200 || len(got) != 4 {
		t.Fatalf("answered %d after %d tries", status, len(got))
	}
	last := got[3]
	if last["temperature"] != nil || last["top_k"] != nil || last["max_tokens"] != nil || last["max_completion_tokens"] != 500.0 || last["reasoning_effort"] != "low" || fmt.Sprint(last["messages"]) != "[map[content:a < b role:user]]" {
		t.Errorf("it was asked %v", last)
	}
	if said := head.Get("X-Inferyard-Without"); said != "temperature, top_k" {
		t.Errorf("the client hears %q", said)
	}
	if r := y.last(); !slices.Equal(r.Without, []string{"temperature", "top_k"}) || r.Status != 200 {
		t.Errorf("the log has %+v", r)
	}
	// It is refused once and never again, and only what was refused is left out.
	if status, _, got = ask("fussy", tool); status != 200 || len(got) != 1 {
		t.Errorf("the second time it took %d tries, %d", len(got), status)
	}
	if status, head, got = ask("fussy", `,"temperature":1`); status != 200 || len(got) != 1 || got[0]["temperature"] != 1.0 || head.Get("X-Inferyard-Without") != "" {
		t.Errorf("a value it does take: %d %v", status, got)
	}
	ask("fussy", `,"reasoning_effort":"huge"`)
	if _, _, got = ask("fussy", `,"reasoning_effort":"low"`); len(got) != 1 || got[0]["reasoning_effort"] != "low" {
		t.Errorf("one effort was refused, and another is gone: %v", got)
	}
	if status, _, got = ask("easy", tool); status != 200 || len(got) != 1 || got[0]["temperature"] != 0.2 || got[0]["max_tokens"] != 500.0 {
		t.Errorf("another model lost them too: %v", got)
	}
	// What the question says, or what the client relies on, is never left out.
	for _, more := range []string{`,"tools":[{"type":"function","function":{"name":"f"}}]`, `,"stop":["END"]`} {
		if status, _, got = ask("fussy", more); status != 400 || len(got) != 1 {
			t.Errorf("without%s it got %d after %d tries", more, status, len(got))
		}
	}
}

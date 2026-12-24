package translate

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGeminiThinking(t *testing.T) {
	for _, tc := range []struct{ config, effort, reasoning string }{
		{`{"thinkingBudget":0}`, `"none"`, ""},
		{`{"thinkingBudget":-1}`, "", `{"enabled":true}`},
		{`{"thinking_budget":4913}`, "", `{"enabled":true,"max_tokens":4913}`},
		{`{"thinkingLevel":"MINIMAL"}`, `"minimal"`, ""},
		{`{"thinkingLevel":"HIGH"}`, `"high"`, ""},
		{`{"includeThoughts":true}`, "", ""},
	} {
		in := `{"contents":[{"parts":[{"text":"go"}]}],"generation_config":{"thinking_config":` + tc.config + `}}`
		chat, _, err := FromGemini([]byte(in), "model", false)
		var top map[string]json.RawMessage
		if err != nil || json.Unmarshal(chat, &top) != nil || string(top["reasoning_effort"]) != tc.effort || string(top["reasoning"]) != tc.reasoning {
			t.Errorf("%s: %s (%v)", tc.config, chat, err)
		}
	}
}

func TestGeminiRefusesLossyRequests(t *testing.T) {
	const prompt = `{"contents":[{"parts":[{"text":"Hello"}]}],`
	for _, in := range []string{
		prompt + `"generationConfig":{"thinkingConfig":{"thinkingBudget":-2}}}`,
		prompt + `"generationConfig":{"thinkingConfig":{"thinkingBudget":0.5}}}`,
		prompt + `"generationConfig":{"thinkingConfig":{"thinkingLevel":"sometimes"}}}`,
		prompt + `"generationConfig":{"thinkingConfig":{"thinkingBudget":0,"thinkingLevel":"HIGH"}}}`,
		prompt + `"generationConfig":{"candidateCount":2}}`,
		prompt + `"tools":[{"googleSearch":{}}]}`,
		prompt + `"cachedContent":"cachedContents/123"}`,
		`{"contents":[{"parts":[{"text":"see this"},{"inlineData":{"mimeType":"audio/wav","data":"YWJj"}}]}]}`,
		`{"contents":[{"parts":[{"functionResponse":{"name":"foo","response":{}}}]}]}`,
		`{"contents":[{"parts":[{"text":"Hello"}]}]} {}`,
	} {
		if _, _, err := FromGemini([]byte(in), "model", false); err == nil {
			t.Errorf("accepted %s", in)
		}
	}
}

func TestGeminiIncompleteToolCall(t *testing.T) {
	// Never pass off a broken call as a valid call with empty arguments.
	for _, reason := range []string{"tool_calls", "length"} {
		g := &Gemini{model: "model"}
		out, err := g.Whole([]byte(`{"choices":[{"message":{"tool_calls":[{"function":{"name":"remove","arguments":"{"}}]},"finish_reason":"` + reason + `"}]}`))
		if reason == "tool_calls" && err == nil {
			t.Errorf("malformed arguments: %s", out)
		}
		if reason == "length" && (err != nil || strings.Contains(string(out), "functionCall") || !strings.Contains(string(out), "MAX_TOKENS")) {
			t.Errorf("truncated answer: %s %v", out, err)
		}
	}
}

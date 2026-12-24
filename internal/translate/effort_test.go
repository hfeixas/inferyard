package translate

import (
	"encoding/json"
	"testing"
)

func effortTop(t *testing.T, body string) map[string]json.RawMessage {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &top); err != nil {
		t.Fatal(err)
	}
	return top
}

func TestEffortDialects(t *testing.T) {
	for _, c := range []struct {
		body, api, log, tier string
		convert              bool
	}{
		{`{"reasoning_effort":"max"}`, "chat", "max", "max", false},
		{`{"reasoning_effort":"off"}`, "chat", "none", "none", true},
		{`{"reasoningEffort":"xhigh"}`, "chat", "xhigh", "xhigh", true},
		{`{"extra_body":{"google":{"thinking_config":{"thinking_level":"HIGH"}}}}`, "chat", "high", "high", true},
		{`{"thinking":{"type":"enabled","budgetTokens":10000}}`, "messages", "enabled:10000", "high", true},
		{`{"reasoning":{"effort":"xhigh","summary":"auto"}}`, "responses", "xhigh", "xhigh", false},
		{`{"reasoning":{"effort":"low"}}`, "chat", "low", "low", true},
		{`{"reasoning":{"enabled":true,"max_tokens":8000}}`, "chat", "enabled:8000", "high", false},
		{`{"reasoning":{"enabled":false,"effort":"high"}}`, "chat", "none", "none", true},
		{`{"chat_template_kwargs":{"thinking":true}}`, "chat", "enabled", "medium", false},
		{`{"chat_template_kwargs":{"enable_thinking":true,"reasoning_effort":"xhigh"}}`, "chat", "xhigh", "xhigh", false},
		{`{"chat_template_kwargs":{"enable_thinking":false},"reasoning_effort":"max"}`, "chat", "none", "none", true},
		{`{"enable_thinking":false}`, "messages", "none", "none", true},
		{`{"thinking":{"type":"adaptive"}}`, "messages", "adaptive", "medium", false},
		{`{"thinking":{"type":"adaptive"},"output_config":{"effort":"max"}}`, "messages", "max", "max", false},
		{`{"thinking":{"type":"enabled","budget_tokens":7999}}`, "messages", "enabled:7999", "medium", false},
		{`{"thinking":{"type":"enabled","budget_tokens":16000}}`, "chat", "enabled:16000", "high", true},
		{`{"thinking":{"type":"disabled"},"output_config":{"effort":"high"}}`, "messages", "none", "none", true},
		{`{"thinkingConfig":{"thinkingLevel":"MINIMAL"}}`, "chat", "minimal", "minimal", true},
		{`{"generationConfig":{"thinkingConfig":{"thinkingBudget":-1}}}`, "chat", "auto", "medium", true},
		{`{"generation_config":{"thinking_config":{"thinking_budget":0}}}`, "chat", "none", "none", true},
		{`{"thinking_budget":1024}`, "chat", "enabled:1024", "low", true},
		{`{"think":"high"}`, "chat", "high", "high", true},
		{`{"think":true}`, "chat", "enabled", "medium", true},
		{`{"think":false}`, "chat", "none", "none", true},
		{`{"reasoning_effort":"private input","thinking":{"type":"sometimes"},"think":"unknown"}`, "chat", "", "", false},
		{`{"reasoning":{"summary":"auto","max_tokens":"123"},"thinkingBudget":1.5,"thinking_level":"THINKING_LEVEL_UNSPECIFIED"}`, "chat", "", "", false},
	} {
		top := effortTop(t, c.body)
		e := ReadEffort(top)
		convert := NeedsEffortConversion(top, c.api)
		if e.String() != c.log || e.Tier() != c.tier || convert != c.convert {
			t.Errorf("%s: got %q (%q), convert=%v; want %q (%q), convert=%v", c.body, e.String(), e.Tier(), convert, c.log, c.tier, c.convert)
		}
	}
}

func TestEffortRemapAndRemoval(t *testing.T) {
	top := effortTop(t, `{"reasoning":{"summary":"auto","enabled":true,"max_tokens":9000},"chat_template_kwargs":{"thinking":true,"language":"pt"},"output_config":{"format":{"type":"json_schema"}},"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"},"temperature":0.2},"max_tokens":12000}`)
	e := ReadEffort(top)
	ApplyEffort(top, "messages", e.WithTier("high"))
	same(t, top["thinking"], `{"type":"enabled","budget_tokens":9000}`)
	ApplyEffort(top, "responses", e.WithTier("low"))
	same(t, encode(top), `{"reasoning":{"summary":"auto","effort":"low"},"chat_template_kwargs":{"language":"pt"},"output_config":{"format":{"type":"json_schema"}},"generationConfig":{"temperature":0.2},"max_tokens":12000}`)
	ApplyEffort(top, "messages", e.WithTier("none"))
	same(t, top["thinking"], `{"type":"disabled"}`)
	same(t, top["output_config"], `{"format":{"type":"json_schema"}}`)
	ApplyEffort(top, "messages", Effort{})
	same(t, encode(top), `{"reasoning":{"summary":"auto"},"chat_template_kwargs":{"language":"pt"},"output_config":{"format":{"type":"json_schema"}},"generationConfig":{"temperature":0.2},"max_tokens":12000}`)
}

func TestEffortAcrossTranslators(t *testing.T) {
	chat, err := Request([]byte(`{"thinking":{"type":"disabled"},"output_config":{"effort":"high"}}`), "m")
	if err != nil {
		t.Fatal(err)
	}
	same(t, effortTop(t, string(chat))["reasoning_effort"], `"none"`)
	resp, err := ToResponses(chat, "m", nil)
	if err != nil {
		t.Fatal(err)
	}
	same(t, effortTop(t, string(resp.Body))["reasoning"], `{"effort":"none"}`)
	chat, _, err = FromResponses([]byte(`{"reasoning":{"enabled":false}}`), "m")
	if err != nil {
		t.Fatal(err)
	}
	msg, _, err := ToMessages(chat, "m", 0)
	if err != nil {
		t.Fatal(err)
	}
	top := effortTop(t, string(msg))
	same(t, top["thinking"], `{"type":"disabled"}`)
	if top["output_config"] != nil {
		t.Errorf("off must not be replaced with a positive effort: %s", msg)
	}
	for _, c := range []struct{ think, want string }{{"false", "none"}, {"true", "enabled"}, {`"max"`, "max"}} {
		a, err := FromOllama("generate", []byte(`{"model":"m","prompt":"hello","think":`+c.think+`}`))
		if err != nil {
			t.Fatal(err)
		}
		if got := ReadEffort(effortTop(t, string(a.Body))).String(); got != c.want {
			t.Errorf("think=%s became %s, want %s", c.think, got, c.want)
		}
	}
}

func TestMessageBudgetMustFit(t *testing.T) {
	msg, _, err := ToMessages([]byte(`{"max_completion_tokens":8000,"reasoning":{"max_tokens":8000},"output_config":{"format":{"type":"json_schema"}}}`), "m", 0)
	if err != nil {
		t.Fatal(err)
	}
	top := effortTop(t, string(msg))
	same(t, top["max_tokens"], `8000`)
	same(t, top["thinking"], `{"type":"adaptive"}`)
	same(t, top["output_config"], `{"effort":"high","format":{"type":"json_schema"}}`)
}

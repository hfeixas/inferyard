package detect

import (
	"reflect"
	"strings"
	"testing"
)

func TestEnrichThinListings(t *testing.T) {
	for _, tt := range []struct {
		id               string
		context, output  int
		vision, required bool
		levels           string
	}{
		{"FW-DeepSeek-V4.1-Flash-1214", 1_048_576, 0, true, false, "none low high max"},
		{"DeepSeek-V4.1-Flash-1214", 1_048_576, 393_216, true, false, "none low high max"},
		{"accounts/fireworks/models/deepseek-v4p1-flash-1214", 1_048_576, 0, true, false, "none low high max"},
		{"FW-GLM-5.3", 1_048_576, 131_072, false, true, "low high max"},
		{"FW-Qwen4-Max", 262_144, 0, true, false, ""},
		{"mistral-large-4-latest", 1_048_576, 0, true, true, "low medium high"},
		{"openai/gpt-6.3-astra-2026-12-11", 1_050_000, 128_000, true, true, "low medium high xhigh max"},
	} {
		m := Enrich(Model{ID: tt.id, Kind: "chat"})
		if m.ID != tt.id || m.Context != tt.context || m.Output != tt.output || !m.VisionKnown || m.Vision != tt.vision || m.ToolSupport == nil || !*m.ToolSupport {
			t.Errorf("%s: got %+v", tt.id, m)
		}
		r := m.Reasoning
		if r == nil || !r.Supported || r.Required != tt.required || strings.Join(r.Efforts, " ") != tt.levels {
			t.Errorf("%s: reasoning %+v", tt.id, r)
		}
	}
}

func TestEnrichPreservesRuntime(t *testing.T) {
	for _, reported := range []*Reasoning{{}, {Supported: true}, {Supported: true, Efforts: []string{"none", "low"}, Default: "low"}} {
		m := Model{ID: "mistral-large-4-latest", Context: 8192, Output: 2048, VisionKnown: true, ToolSupport: new(false), Reasoning: reported}
		got := Enrich(m)
		if got.Context != 8192 || got.Output != 2048 || got.Vision || got.ToolSupport == nil || *got.ToolSupport || !reflect.DeepEqual(got.Reasoning, reported) {
			t.Errorf("overrode runtime capabilities: %+v, reasoning %+v", got, got.Reasoning)
		}
	}
	m := Enrich(Model{ID: "FW-GLM-5.3", Vision: true})
	if !m.Vision || m.Context != 1_048_576 {
		t.Errorf("legacy vision flag lost or limits not filled: %+v", m)
	}
}

func TestEnrichDoesNotGuess(t *testing.T) {
	for _, m := range []Model{
		{ID: "tenant/FW-GLM-5.3"}, {ID: "FW-mistral-large-4-latest"}, {ID: "mistral-large-4-preview"},
		{ID: "deepseek-ai/DeepSeek-V4.1-Flash-1215"}, {ID: "deepseek-v4.1-flash-1214-finetune"},
		{ID: "Qwen4-Max", Kind: "embedding"}, {ID: "openai/gpt-6.3-astra-2027-01-01"},
	} {
		if got := Enrich(m); !reflect.DeepEqual(got, m) {
			t.Errorf("inferred capabilities for %+v: %+v", m, got)
		}
	}
}

func TestEnrichIndependentDeployments(t *testing.T) {
	a := Enrich(Model{ID: "FW-GLM-5.3"})
	*a.ToolSupport = false
	a.Reasoning.Efforts[0] = "none"
	b := Enrich(Model{ID: a.ID})
	if !*b.ToolSupport || b.Reasoning.Efforts[0] != "low" {
		t.Fatal("one deployment changed another's capabilities")
	}
}

func TestRegistryWireDialects(t *testing.T) {
	if ChatOff("Qwen4-Max") != "enable_thinking" || ChatOff("Qwen/Qwen4-35B-A3B") != "chat_template_kwargs.enable_thinking" || ChatOff("FW-Qwen4-Max") != "" {
		t.Error("Qwen native, template and Fireworks controls must stay separate")
	}
	if !ToolsNeedResponses("openai/gpt-6.1-sol-2026-09-29") || ToolsNeedResponses("tenant/gpt-6.1-sol") || ToolsNeedResponses("gpt-5.4-mini") {
		t.Error("tool protocol must follow the exact snapshot, not an arbitrary suffix or family")
	}
}

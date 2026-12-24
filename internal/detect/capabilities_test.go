package detect

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
)

func TestModelCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		want         Model
	}{
		{"Anthropic", `"max_input_tokens":1000000,"max_tokens":128000,"capabilities":{"image_input":{"supported":true},"effort":{"supported":true,"low":{"supported":true},"xhigh":{"supported":false},"high":{"supported":true}},"thinking":{"supported":true,"types":{"adaptive":{"supported":true},"disabled":{"supported":false},"enabled":{"supported":false}}}}`,
			Model{Context: 1000000, Output: 128000, VisionKnown: true, Vision: true, Reasoning: &Reasoning{Supported: true, Required: true, AdaptiveOnly: true, Efforts: []string{"low", "high"}}}},
		{"TensorFold", `"max_model_len":1048576,"max_output_tokens":65536,"capabilities":{"vision":false,"tools":true,"reasoning":true},"reasoning":{"supported_efforts":["none","low","high","max"],"default_effort":"high","mandatory":false}`,
			Model{Context: 1048576, Output: 65536, VisionKnown: true, ToolSupport: new(true), Reasoning: &Reasoning{Supported: true, Efforts: []string{"none", "low", "high", "max"}, Default: "high"}}},
		{"mandatory beats contradictory off", `"capabilities":{"reasoning":{"supported_efforts":["none","high"],"mandatory":true,"default_effort":"none"}}`,
			Model{Reasoning: &Reasoning{Supported: true, Efforts: []string{"high"}, Required: true}}},
		{"Codex mixed list", `"supported_reasoning_levels":[{"effort":"minimal"},"LOW",{},"invalid",{"level":"low"},null,{"effort":"xhigh","description":"extra"}],"default_reasoning_level":"minimal","input_modalities":["text"]`,
			Model{VisionKnown: true, Reasoning: &Reasoning{Supported: true, Efforts: []string{"minimal", "low", "xhigh"}, Default: "minimal"}}},
		{"OpenRouter", `"context_length":200000,"top_provider":{"context_length":100000,"max_completion_tokens":8000},"architecture":{"input_modalities":["text","image"]},"supported_parameters":["tools","reasoning"]`,
			Model{Context: 200000, Output: 8000, VisionKnown: true, Vision: true, ToolSupport: new(true), Reasoning: &Reasoning{Supported: true}}},
		{"explicit negatives win over hints", `"supports_vision":false,"tools":false,"reasoning":false,"supported_reasoning_levels":["high"],"labels":["vision","reasoning","tools"]`,
			Model{VisionKnown: true, ToolSupport: new(false), Reasoning: &Reasoning{}}},
		{"unrelated and malformed fields are unknown", `"reasoning":{"supported_efforts":["odd",true]},"vision":"false","supports_tools":{},"input_types":["text",5],"max_model_len":-1,"max_output_tokens":"?","capabilities":{"thinking":"false","tools":{"supported":null}}`, Model{}},
		{"metadata can fill individual gaps", `"context_window":4096,"limits":{"context":100,"output":"?"},"metadata":{"limits":{"output":1024},"capabilities":{"image_input":{"supported":false},"thinking":{"supported":true},"tool_use":{"supported":false}}}`,
			Model{Context: 4096, Output: 1024, VisionKnown: true, ToolSupport: new(false), Reasoning: &Reasoning{Supported: true}}},
		{"Google", `"inputTokenLimit":1048576,"outputTokenLimit":65536,"thinking":true`, Model{Context: 1048576, Output: 65536, Reasoning: &Reasoning{Supported: true}}},
		{"native switch only", `"reasoning":true,"unknown":"x","capabilities":["vision",null,"tools"]`, Model{VisionKnown: true, Vision: true, ToolSupport: new(true), Reasoning: &Reasoning{Supported: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var list listed
			r := reply{status: 200, body: []byte(`{"data":[{"id":"m",` + tc.fields + `},{"id":"b","max_completion_tokens":48}]}`)}
			if !r.list(&list) {
				t.Fatal("rejected model list")
			}
			var s Server
			s.models(list)
			if len(s.Models) != 2 || s.Models[1].Output != 48 {
				t.Fatalf("lost subsequent model: %+v", s.Models)
			}
			tc.want.ID, tc.want.Kind, tc.want.Loaded = "m", "chat", true
			if got := s.Models[0]; !reflect.DeepEqual(got, tc.want) {
				have, _ := json.Marshal(got)
				want, _ := json.Marshal(tc.want)
				t.Errorf("got %s, want %s", have, want)
			}
		})
	}
}

func TestLMStudioInstanceCapabilities(t *testing.T) {
	l := fake(t, map[string]string{
		"/v1/models": `{"data":[{"id":"custom-name"},{"id":"cold"}]}`,
		"/api/v1/models": `{"models":[
 			{"type":"llm","key":"disk-key","max_context_length":131072,"loaded_instances":[
 				{"id":"default","config":{"context_length":16384}},
 				{"id":"custom-name","config":{"context_length":2048}}],
 				"capabilities":{"vision":false,"trained_for_tool_use":true,"reasoning":{"allowed_options":["off","on"],"default":"off"}}},
 			{"type":"llm","key":"cold","loaded_instances":[],"capabilities":{"trained_for_tool_use":false},"max_context_length":32768}
 		]}`,
	}, 0)
	s, ok := Look(t.Context(), l, "")
	if !ok || s.Engine != "lmstudio" || len(s.Models) != 2 {
		t.Fatalf("instance list: %+v", s)
	}
	x, y := s.Models[0], s.Models[1]
	if !x.Loaded || x.Context != 2048 || !x.VisionKnown || x.Vision || x.ToolSupport == nil || !*x.ToolSupport || !reflect.DeepEqual(x.Reasoning, &Reasoning{Supported: true, Default: "none"}) {
		t.Errorf("custom instance: %+v, reasoning %+v", x, x.Reasoning)
	}
	if y.Loaded || y.Context != 32768 || y.ToolSupport == nil || *y.ToolSupport || y.VisionKnown || y.Reasoning != nil {
		t.Errorf("on disk: %+v", y)
	}
}

func TestOllamaCapabilitiesAndLoadedContext(t *testing.T) {
	var version, calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			fmt.Fprintf(w, `{"models":[{"name":"warm","digest":"v%d"},{"name":"cold","digest":"constant"},{"name":"other"}]}`, version.Load())
		case "/api/ps":
			fmt.Fprint(w, `{"models":[{"name":"warm","context_length":8192}]}`)
		case "/api/show":
			var body struct{ Model string }
			if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test" || json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("missing signed model lookup")
				http.Error(w, "invalid", 400)
				return
			}
			switch body.Model {
			case "warm":
				calls.Add(1)
				if version.Load() == 0 {
					fmt.Fprint(w, `{"model_info":{"qwen.context_length":131072},"capabilities":["completion","vision","tools","thinking"]}`)
				} else {
					fmt.Fprint(w, `{"capabilities":["completion"]}`)
				}
			case "cold":
				calls.Add(1)
				fmt.Fprint(w, `{"model_info":{"general.architecture":"llama","llama.context_length":32768,"other.context_length":131072},"capabilities":["completion"]}`)
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := Server{Base: server.URL, Key: "test"}
	for i := range 3 {
		version.Store(int32(i / 2))
		s.Models = []Model{{ID: "warm"}, {ID: "cold"}, {ID: "other"}}
		ollama(t.Context(), &s)
		warm, cold, other := s.Models[0], s.Models[1], s.Models[2]
		if !warm.Loaded || warm.Context != 8192 || !warm.VisionKnown || warm.Vision != (i < 2) || warm.ToolSupport == nil || *warm.ToolSupport != (i < 2) || warm.Reasoning == nil || warm.Reasoning.Supported != (i < 2) {
			t.Errorf("loaded model on pass %d: %+v", i, warm)
		}
		if cold.Loaded || cold.Context != 32768 || !cold.VisionKnown || cold.Vision || cold.ToolSupport == nil || *cold.ToolSupport || cold.Reasoning == nil || cold.Reasoning.Supported {
			t.Errorf("on disk: %+v", cold)
		}
		if other != (Model{ID: "other"}) {
			t.Errorf("failed show became a negative: %+v", other)
		}
	}
	if n := calls.Load(); n != 3 {
		t.Errorf("looked up %d models for 3 distinct digests", n)
	}
}

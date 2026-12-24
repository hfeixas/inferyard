package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hfeixas/inferyard/internal/detect"
)

func TestPublishedDeploymentCapabilities(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	y.shape = func(s *detect.Server) {
		for i := range s.Models {
			s.Models[i].Context = 0 // a thin listing, including an unknown ID
		}
		s.Engine = "azure"
	}
	const id = "FW-DeepSeek-V4.1-Flash-1214"
	y.engine("cloud", []string{id, "FW-GLM-5.3", "FW-Qwen4-Max", "mistral-large-4-latest", "private"}, 2, spends(1, 0, 1, 0))
	at := y.g.fleet.backends()[0].place
	const api = "/api/capabilities"
	get := func(path string, headers ...string) string {
		t.Helper()
		res, got := y.send("GET", path, "", headers...)
		if res.StatusCode != 200 {
			t.Fatal(path, res.StatusCode, got)
		}
		return got
	}
	var all struct {
		Data []struct {
			ID      string
			Context int `json:"context_length"`
			Output  int `json:"max_output_tokens"`
		}
	}
	if err := json.Unmarshal([]byte(get("/v1/models")), &all); err != nil {
		t.Fatal(err)
	}
	want := map[string]int{id: 1048576, "FW-GLM-5.3": 1048576, "FW-Qwen4-Max": 262144, "mistral-large-4-latest": 1048576, "private": 0}
	for _, m := range all.Data {
		if ctx, ok := want[m.ID]; ok && ctx != m.Context || m.ID == id && m.Output != 0 || m.ID == "FW-GLM-5.3" && m.Output != 131072 {
			t.Errorf("wrong limits for %s: %+v", m.ID, m)
		}
		delete(want, m.ID)
	}
	if len(want) != 0 {
		t.Fatal("missing", want)
	}
	if body := get("/v1/models/private"); strings.Contains(body, "context_length") || strings.Contains(body, "max_output_tokens") || strings.Contains(body, `"reasoning"`) {
		t.Errorf("invented capabilities: %s", body)
	}
	if body := get("/v1/models/" + id); !strings.Contains(body, `"supported_reasoning_levels":[{"effort":"none"},{"effort":"low"},{"effort":"high"},{"effort":"max"}]`) || !strings.Contains(body, `"default_reasoning_level":"high"`) {
		t.Errorf("missing effort ladder: %s", body)
	}
	if body := get("/api/clouds"); !strings.Contains(body, `"context":262144`) || !strings.Contains(body, `"output":131072`) {
		t.Error(body)
	}
	query := api + "?id=" + id + "&place=" + at
	for _, method := range []string{"GET", "PUT"} {
		if res, got := y.send(method, query, `{"id":"private","context":5000}`); res.StatusCode != 401 {
			t.Fatal("non-admin", method, res.StatusCode, got)
		}
	}
	put := func(code int, text string) {
		t.Helper()
		if res, got := y.send("PUT", api, text, y.admin()...); res.StatusCode != code {
			t.Fatalf("PUT %s: %d %s, want %d", text, res.StatusCode, got, code)
		}
	}
	put(404, `{"id":"nonexistent","context":123}`)
	put(404, `{"id":"private","place":"elsewhere:1","context":123}`)
	for _, part := range []string{`"context":-1`, `"output":2147483648`, `"context":80,"output":100`, `"contexts":123`, `"reasoning":{"supported":true,"efforts":["unknown"]}`, `"reasoning":{"supported":false,"efforts":["low"]}`, `"reasoning":{"supported":true,"efforts":["none","high"],"required":true}`, `"reasoning":{"supported":true,"efforts":["high"],"default":"max"}`} {
		put(400, `{"id":"private",`+part+`}`)
	}
	model, server := `{"id":"`+id+`"`, `{"id":"`+id+`","place":"`+at+`"`
	put(204, model+`,"context":512000,"output":8000,"vision":false,"toolSupport":false}`)
	put(204, server+`,"context":32000,"toolSupport":true,"reasoning":{"supported":false}}`)
	var snapshot struct{ Detected, Model, Server, Effective capabilities }
	if err := json.Unmarshal([]byte(get(query, y.admin()...)), &snapshot); err != nil {
		t.Fatal(err)
	}
	e := snapshot.Effective
	if snapshot.Detected.Context != 1048576 || snapshot.Model.Context != 512000 || snapshot.Server.Context != 32000 || e.Output != 8000 || e.Vision == nil || *e.Vision || e.ToolSupport == nil || !*e.ToolSupport || e.Reasoning == nil || e.Reasoning.Supported {
		t.Fatal(get(query, y.admin()...))
	}
	if x := get("/v1/models/cloud/" + id); !strings.Contains(x, `"max_model_len":32000`) || !strings.Contains(x, `"reasoning":false`) || !strings.Contains(x, `"input_modalities":["text"]`) || !strings.Contains(x, `"supports_tools":true`) {
		t.Error(x)
	}
	if res, got := y.post("/api/show", `{"model":"`+id+`"}`); res.StatusCode != 200 || !strings.Contains(got, `"inferyard.context_length":32000`) || !strings.Contains(got, `"inferyard.max_output_tokens":8000`) || !strings.Contains(got, `"values":[false]`) {
		t.Error(res.StatusCode, got)
	}
	st, _, err := Open(y.dir)
	if err != nil {
		t.Fatal(err)
	}
	if m := st.overrides().resolve(at, detect.Model{ID: id}); m.Context != 32000 || m.Output != 8000 {
		t.Errorf("overrides did not persist: %+v", m)
	}
	put(204, server+`}`)
	if body := get("/v1/models/" + id); !strings.Contains(body, `"context_length":512000`) || !strings.Contains(body, `"supports_tools":false`) || !strings.Contains(body, `"reasoning":true`) {
		t.Error(body)
	}
	put(204, model+`}`)
	if body := get("/v1/models/" + id); !strings.Contains(body, `"context_length":1048576`) || strings.Contains(body, "max_output_tokens") {
		t.Error(body)
	}
}

func TestAutoRequiresCompatibleDeployment(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var asked atomic.Value
	say := func(w http.ResponseWriter, r *http.Request) {
		asked.Store(body(r))
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"yes"},"finish_reason":"stop"}]}`)
	}
	y.shape = func(s *detect.Server) {
		m := &s.Models[0]
		m.Context, m.Output = 64000, 4000
		m.Reasoning = &detect.Reasoning{Supported: true, Required: true, Efforts: []string{"low", "high"}}
		m.ToolSupport, m.VisionKnown = new(false), true
	}
	y.engine("mac", []string{"shared"}, 4, say)
	y.shape = func(s *detect.Server) {
		m := &s.Models[0]
		m.Context, m.Output, m.Vision, m.ToolSupport = 128000, 32000, true, new(true)
		m.Reasoning = &detect.Reasoning{Supported: true, Efforts: []string{"none", "low", "high", "max"}}
	}
	y.engine("spark", []string{"shared"}, 4, say)
	for _, kind := range Kinds {
		if err := y.g.store.SetAuto(kind, "mac/shared", "spark"); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct{ name, ctx, output string }{{"shared", "64000", "4000"}, {"spark/shared", "128000", "32000"}, {"auto", "128000", "32000"}} {
		if res, got := y.send("GET", "/v1/models/"+test.name, ""); res.StatusCode != 200 || !strings.Contains(got, `"context_length":`+test.ctx) || !strings.Contains(got, `"max_output_tokens":`+test.output) {
			t.Error(test.name, res.StatusCode, got)
		}
	}
	const path = "/v1/chat/completions"
	for _, tc := range []struct{ field, machine string }{
		{`"reasoning_effort":"high"`, "mac"},
		{`"reasoning_effort":"none"`, "spark"},
		{`"reasoning_effort":"max"`, "spark"},
		{`"max_tokens":4096`, "spark"},
		{`"tools":[{"type":"function","function":{"name":"read"}}]`, "spark"},
		{`"messages":[{"role":"user","content":[` + picture + `]}]`, "spark"},
	} {
		res, got := y.post(path, `{"model":"auto",`+tc.field+`}`)
		if res.StatusCode != 200 || res.Header.Get("X-Inferyard-Machine") != tc.machine {
			t.Errorf("%s: %d %s (%s)", tc.field, res.StatusCode, res.Header.Get("X-Inferyard-Machine"), got)
		}
	}
	res, got := y.post("/v1/messages", `{"model":"auto","max_tokens":200,"thinking":{"type":"adaptive"},"output_config":{"effort":"max"},"messages":[{"role":"user","content":"Think"}]}`)
	if res.StatusCode != 200 || res.Header.Get("X-Inferyard-Machine") != "spark" || !strings.HasPrefix(res.Header.Get("X-Inferyard-Why"), "reasoning:") || !strings.Contains(asked.Load().(string), `"reasoning_effort":"max"`) {
		t.Fatal(res.StatusCode, res.Header, got, asked.Load())
	}
	asked.Store("")
	for _, req := range []string{`{"model":"auto","reasoning_effort":"xhigh"}`, `{"model":"mac/shared","thinking":{"type":"disabled"}}`} {
		if res, got := y.post(path, req); res.StatusCode != 400 || asked.Load() != "" {
			t.Error(req, res.StatusCode, got, asked.Load())
		}
	}
	res, got = y.post("/v1/responses", `{"model":"mac/shared","reasoning":{"effort":"max"},"input":"hi"}`)
	r := y.last()
	if res.StatusCode != 200 || !strings.Contains(asked.Load().(string), `"reasoning_effort":"high"`) || r.EffortRequested != "max" || r.EffortSent != "high" || r.EffortNote == "" || res.Header.Get("X-Inferyard-Effort-Sent") != "high" {
		t.Error(res.StatusCode, got, asked.Load(), r)
	}
}

func TestEffortOnTheWire(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var sent atomic.Value
	record := func(w http.ResponseWriter, r *http.Request) {
		sent.Store(r.URL.Path + " " + body(r))
		switch r.URL.Path {
		case "/v1/responses":
			fmt.Fprint(w, `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"yes"}]}]}`)
		case "/v1/messages":
			fmt.Fprint(w, `{"id":"msg_1","type":"message","content":[{"type":"text","text":"yes"}],"stop_reason":"end_turn"}`)
		default:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"yes"},"finish_reason":"stop"}]}`)
		}
	}
	y.made("fold", "tensorfold", "chat", []string{"chat", "messages"}, []string{"deepseek-v41-flash-1214-official"}, record)
	y.made("foundry", "azure", "chat", []string{"chat", "responses"}, []string{"gpt-6.3-astra", "gpt-4o-mini"}, record)
	y.made("router", "openrouter", "chat", []string{"chat"}, []string{"routed"}, record)
	y.made("claude", "anthropic", "chat", []string{"messages"}, []string{"claude-opus-5-6", "manual"}, record)
	y.made("google", "gemini", "chat", []string{"chat"}, []string{"with-budget"}, record)
	y.made("ml", "vllm", "chat", []string{"chat"}, []string{"Qwen4-35B-A3B"}, record)
	const chat, messages = "/v1/chat/completions", "/v1/messages"
	for _, tc := range []struct {
		path, request, asked, forwarded string
		want, absent                    []string
	}{
		{chat, `{"model":"gpt-6.3-astra","messages":[{"role":"user","content":"x"}],"tools":[{"type":"function","function":{"name":"read","parameters":{"type":"object"}}}],"reasoning_effort":"max"}`, "max", "max",
			[]string{"/v1/responses ", `"reasoning":{"effort":"max"}`, `"name":"read"`}, []string{`"reasoning_effort"`}},
		{chat, `{"model":"gpt-4o-mini","messages":[],"reasoningEffort":"low"}`, "low", "",
			[]string{chat}, []string{`"reasoning`}},
		{"/api/chat", `{"model":"deepseek-v41-flash-1214-official","stream":false,"think":false,"messages":[{"role":"user","content":"x"}]}`, "none", "none",
			[]string{`"reasoning_effort":"none"`}, []string{`"chat_template_kwargs"`}},
		{"/api/generate", `{"model":"deepseek-v41-flash-1214-official","stream":false,"think":true,"prompt":"x"}`, "enabled", "high",
			[]string{`"reasoning_effort":"high"`}, nil},
		{chat, `{"model":"Qwen4-35B-A3B","messages":[],"reasoning_effort":"none","chat_template_kwargs":{"language":"pt"}}`, "none", "none",
			[]string{`"enable_thinking":false`, `"language":"pt"`}, []string{`"reasoning_effort"`}},
		{chat, `{"model":"Qwen4-35B-A3B","messages":[],"reasoningEffort":"max"}`, "max", "xhigh",
			[]string{`"chat_template_kwargs":{"enable_thinking":true,"reasoning_effort":"xhigh"}`}, []string{`"reasoningEffort"`}},
		{messages, `{"model":"deepseek-v41-flash-1214-official","messages":[],"max_tokens":50,"thinking":{"type":"disabled"},"output_config":{"format":{"type":"json_schema"},"effort":"max"}}`, "none", "none",
			[]string{`"thinking":{"type":"disabled"}`, `"format":{"type":"json_schema"}`}, []string{`"effort"`}},
		{messages, `{"model":"claude-opus-5-6","messages":[],"max_tokens":20000,"thinking":{"type":"enabled","display":"omitted","budget_tokens":12000}}`, "enabled:12000", "high",
			[]string{`"type":"adaptive"`, `"effort":"high"`, `"display":"omitted"`}, []string{"budget_tokens"}},
		{"/v1/responses", `{"model":"manual","input":"hi","max_output_tokens":3000,"reasoning":{"max_tokens":1500}}`, "enabled:1500", "enabled:1500",
			[]string{messages, `"budget_tokens":1500`, `"type":"enabled"`}, nil},
		{messages, `{"model":"routed","messages":[],"thinking":{"type":"enabled","budget_tokens":8000},"max_tokens":10000}`, "enabled:8000", "enabled:8000",
			[]string{`"reasoning":{"max_tokens":8000}`}, []string{`"reasoning_effort"`}},
		{"/v1beta/models/with-budget:generateContent", `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingBudget":2400}}}`, "enabled:2400", "enabled:2400",
			[]string{`"thinking_config":{"thinking_budget":2400}`}, []string{`"reasoning_effort"`}},
	} {
		sent.Store("")
		res, got := y.post(tc.path, tc.request)
		r, wire := y.last(), sent.Load().(string)
		if res.StatusCode != 200 || r.EffortRequested != tc.asked || r.EffortSent != tc.forwarded || tc.asked != tc.forwarded && r.EffortNote == "" {
			t.Errorf("%s: %d %s: effort %q to %q (%s), wire %s", tc.request, res.StatusCode, got, r.EffortRequested, r.EffortSent, r.EffortNote, wire)
		}
		for _, match := range tc.want {
			if !strings.Contains(wire, match) {
				t.Errorf("%s: missing %s in %s", tc.request, match, wire)
			}
		}
		for _, match := range tc.absent {
			if strings.Contains(wire, match) {
				t.Errorf("%s: unwanted %s in %s", tc.request, match, wire)
			}
		}
	}
}

func TestExplicitOffSurvivesCachedRefusalAndFallback(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	var stripped atomic.Int32
	say := func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(body(r), `"reasoning_effort"`) {
			stripped.Add(1)
		} else if r.Header.Get("Authorization") == "Bearer secret-of-mac" {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"param":"reasoning_effort","code":"unsupported_parameter","message":"no such setting"}}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`)
	}
	y.engine("mac", []string{"old"}, 2, say)
	const path = "/v1/chat/completions"
	for range 2 {
		res, got := y.post(path, `{"model":"old","reasoning_effort":"high","messages":[]}`)
		r := y.last()
		if res.StatusCode != 200 || r.EffortRequested != "high" || r.EffortSent != "" || r.EffortNote == "" || !slices.Contains(r.Without, "reasoning_effort") {
			t.Fatal(res.StatusCode, got, r)
		}
	}
	if res, got := y.post(path, `{"model":"old","reasoning_effort":"none","messages":[]}`); res.StatusCode != 400 || stripped.Load() != 2 {
		t.Error("off removed", res.StatusCode, got, stripped.Load())
	}
	y.engine("spark", []string{"new"}, 2, say)
	if err := y.g.store.SetAuto("chat", "mac", "spark"); err != nil {
		t.Fatal(err)
	}
	for _, e := range []string{"none", "high"} {
		res, got := y.post(path, `{"model":"auto:chat","reasoning_effort":"`+e+`","messages":[]}`)
		r := y.last()
		if res.StatusCode != 200 || r.Machine != "spark" || r.EffortSent != e || r.EffortNote != "" || stripped.Load() != 2 {
			t.Error(e, res.StatusCode, got, r)
		}
	}
}

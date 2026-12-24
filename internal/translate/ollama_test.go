package translate

import (
	"encoding/json"
	"strings"
	"testing"
)

// The second turn of a chat with a tool, as Ollama's own documentation and its Python client have it: no ids, arguments as
// an object, and the result named after its tool.
func TestOllamaChatRequest(t *testing.T) {
	a, err := FromOllama("chat", []byte(`{"model":"coding","messages":[
		{"role":"user","content":"what is the weather in Toronto and Tokyo?","images":["iVBORw0KGgo="]},
		{"role":"assistant","content":"","thinking":"hm","tool_calls":[{"function":{"name":"get_temperature","arguments":{"city":"Toronto","n":12345678901234567}}},{"function":{"name":"get_wind","arguments":{"city":"Tokyo"}}}]},
		{"role":"tool","content":"5 km/h","tool_name":"get_wind"},
		{"role":"tool","content":"11 degrees celsius","tool_name":"get_temperature"}],
		"tools":[{"type":"function","function":{"name":"get_temperature","parameters":{"type":"object"}}}],
		"options":{"temperature":0,"num_predict":50,"num_ctx":8192,"stop":["END"],"seed":7},"format":{"type":"object","properties":{"a":{"type":"string"}}},"think":false,"keep_alive":"5m"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !a.Stream || a.API != "chat" || a.Empty {
		t.Errorf("%+v", a)
	}
	for _, want := range []string{
		`{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}`, `"reasoning_content":"hm"`,
		`"arguments":"{\"city\":\"Toronto\",\"n\":12345678901234567}"`, `"id":"call_1_0"`,
		`{"content":"5 km/h","role":"tool","tool_call_id":"call_1_1"},{"content":"11 degrees celsius","role":"tool","tool_call_id":"call_1_0"}`,
		`"temperature":0`, `"max_tokens":50`, `"stop":["END"]`, `"seed":7`, `"type":"json_schema"`, `"reasoning_effort":"none"`, `"stream":true`, `"include_usage":true`,
	} {
		if !contains(a.Body, want) {
			t.Errorf("missing %s in %s", want, a.Body)
		}
	}
	for _, no := range []string{"num_ctx", "keep_alive", `"options"`} {
		if strings.Contains(string(a.Body), no) {
			t.Errorf("%s was passed on", no)
		}
	}
}

// contains compares JSON whatever the order of its keys.
func contains(body []byte, want string) bool {
	if strings.Contains(string(body), want) {
		return true
	}
	var w any
	if json.Unmarshal([]byte(want), &w) == nil {
		again, _ := json.Marshal(w)
		return strings.Contains(string(body), strings.ReplaceAll(string(again), `\u0026`, "&"))
	}
	return false
}

func TestOllamaGenerate(t *testing.T) {
	a, _ := FromOllama("generate", []byte(`{"model":"m","prompt":"Why?","system":"Be short","stream":false,"format":"json"}`))
	if a.API != "chat" || a.Stream || !contains(a.Body, `{"content":"Be short","role":"system"},{"content":"Why?","role":"user"}`) || !contains(a.Body, `"type":"json_object"`) {
		t.Errorf("%+v %s", a, a.Body)
	}
	a, _ = FromOllama("generate", []byte(`{"model":"m","prompt":"<fim_prefix>def f(","raw":true}`)) // an editor's completion
	if a.API != "completions" || !contains(a.Body, `"prompt":"<fim_prefix>def f("`) {
		t.Errorf("%+v %s", a, a.Body)
	}
	if a, _ = FromOllama("generate", []byte(`{"model":"m"}`)); !a.Empty {
		t.Error("asking to load a model was taken for a request")
	}
	for _, bad := range []string{`{}`, `nonsense`} {
		if _, err := FromOllama("generate", []byte(bad)); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
	if _, err := FromOllama("chat", []byte(`{"model":"m","messages":[{"role":"tool","content":"x"}]}`)); err == nil {
		t.Error("a result without a call was taken")
	}
}

func TestToOllama(t *testing.T) {
	a, _ := FromOllama("chat", []byte(`{"model":"coding","messages":[{"role":"user","content":"x"}]}`))
	o := NewToOllama(a)
	var lines []obj
	for _, d := range []string{
		`{"choices":[{"delta":{"role":"assistant","content":""}}]}`, `{"choices":[{"delta":{"reasoning_content":"Hm"}}]}`, `{"choices":[{"delta":{"content":"Let me look."}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"get_weather","arguments":"{\"city\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Tokyo\"}"}}]}}]}`, `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":169,"completion_tokens":15,"prompt_tokens_details":{"cached_tokens":100}}}`, `[DONE]`, `{"choices":[{"delta":{"content":"late"}}]}`,
	} {
		for _, l := range strings.Split(strings.TrimSpace(string(o.Data([]byte(d)))), "\n") {
			if l != "" {
				in, err := decode([]byte(l))
				if err != nil {
					t.Fatal(err, l)
				}
				lines = append(lines, in)
			}
		}
	}
	if len(lines) != 4 {
		t.Fatalf("%d lines: %v", len(lines), lines)
	}
	m := func(i int) obj { return asObj(lines[i]["message"]) }
	call := asObj(asList(m(2)["tool_calls"])[0]["function"])
	if m(0)["thinking"] != "Hm" || m(1)["content"] != "Let me look." || call["name"] != "get_weather" || asObj(call["arguments"])["city"] != "Tokyo" || lines[2]["done"] != false {
		t.Errorf("%v", lines)
	}
	if l := lines[3]; l["done"] != true || l["done_reason"] != "stop" || num(l["prompt_eval_count"]) != 169 || num(l["eval_count"]) != 15 || num(l["total_duration"]) <= 0 || num(l["prompt_eval_cached_count"]) != 100 || l["model"] != "coding" {
		t.Errorf("%v", l)
	}
	o = NewToOllama(a)
	if got := string(o.Data([]byte(`{"error":{"message":"It stopped."}}`))); got != `{"error":"It stopped."}`+"\n" {
		t.Error(got)
	}
}

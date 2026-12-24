package gateway

import (
	"reflect"
	"testing"
)

func TestResponseSignalsChat(t *testing.T) {
	var s responseSignals
	var r Record
	s.observe([]byte(`{"choices":[{"index":0,"delta":{"reasoning_content":"private thought"}},{"index":1,"delta":{"tool_calls":[{"index":0,"function":{"name":"read"}}]}}]}`), &r)
	s.observe([]byte(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"name":"mc"}},{"index":0,"function":{"arguments":"{"}}]}}]}`), &r)
	s.observe([]byte(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"name":"p__box__read"}}]}}]}`), &r)
	if !r.Reasoning || r.ReasoningTokens != 0 || !r.Tools || r.ToolCalls != 3 || r.MCPCalls != 1 {
		t.Fatalf("before the stream finishes: %+v", r)
	}
	for range 2 {
		s.observe([]byte(`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"42"}}]}}]}`), &r)
		s.observe([]byte(`{"choices":[{"message":{"tool_calls":[{"type":"function","function":{"name":"read"}},{"type":"function","function":{"name":"mcp__box__read"}}]}}]}`), &r)
		s.observe([]byte(`{"choices":[],"usage":{"completion_tokens":80,"completion_tokens_details":{"reasoning_tokens":12}}}`), &r)
	}
	if r.ToolCalls != 3 || r.MCPCalls != 1 || r.ReasoningTokens != 12 {
		t.Errorf("after repeated deltas, snapshots and usage: %+v", r)
	}
}

func TestResponseSignalsResponses(t *testing.T) {
	var s responseSignals
	var r Record
	for _, data := range []string{
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"private"}`,
		`{"type":"response.function_call_arguments.delta","output_index":1,"delta":"{"}`,
		`{"type":"response.output_item.added","output_index":2,"item":{"type":"mcp_call","name":"read"}}`,
		`{"type":"response.mcp_call_arguments.delta","output_index":2,"delta":"{}"}`,
		`{"type":"response.mcp_call.completed","output_index":2}`,
		`{"type":"response.output_item.done","output_index":2,"item":{"type":"mcp_call","name":"read"}}`,
	} {
		s.observe([]byte(data), &r)
	}
	if r.ToolCalls != 2 || r.MCPCalls != 1 || !r.Reasoning {
		t.Fatalf("before the final snapshot: %+v", r)
	}
	const snapshot = `{"output":[{"type":"reasoning"},{"type":"function_call","name":"mcp__box__read"},{"type":"mcp_call"},{"type":"custom_tool_call"},{"type":"mcp_list_tools"},{"type":"mcp_approval_request"},{"type":"function_call_output"}],"usage":{"output_tokens_details":{"reasoning_tokens":9}}}`
	s.observe([]byte(`{"type":"response.completed","response":`+snapshot+`}`), &r)
	if r.ToolCalls != 3 || r.MCPCalls != 2 || r.ReasoningTokens != 9 {
		t.Errorf("after the final snapshot: %+v", r)
	}
	var whole Record
	new(responseSignals).observe([]byte(snapshot), &whole)
	if !reflect.DeepEqual(r, whole) {
		t.Errorf("whole: %+v, streamed: %+v", whole, r)
	}
}

func TestResponseSignalsAnthropic(t *testing.T) {
	var s responseSignals
	var r Record
	for _, data := range []string{
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"private"}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"mcp_tool_use","name":"read"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"}"}}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"mcp_tool_result","content":[{"type":"tool_use"}]}}`,
		`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","name":"mcp__box__read"}}`,
		`{"type":"message_delta","usage":{"output_tokens":40}}`,
	} {
		s.observe([]byte(data), &r)
	}
	if !r.Reasoning || r.ReasoningTokens != 0 || r.ToolCalls != 2 || r.MCPCalls != 2 {
		t.Errorf("streamed: %+v", r)
	}
	var whole Record
	new(responseSignals).observe([]byte(`{"type":"message","content":[{"type":"redacted_thinking"},{"type":"server_tool_use"},{"type":"tool_use","name":"read"},{"type":"mcp_tool_use"}]}`), &whole)
	if !whole.Reasoning || !whole.Tools || whole.ToolCalls != 3 || whole.MCPCalls != 1 {
		t.Errorf("whole: %+v", whole)
	}
}

func TestResponseSignalsGemini(t *testing.T) {
	var s responseSignals
	var r Record
	s.observe([]byte(`{"candidates":[{"content":{"parts":[{"thought":true,"text":"private"}]}}]}`), &r)
	if !r.Reasoning || r.ReasoningTokens != 0 {
		t.Fatalf("before usage: %+v", r)
	}
	for range 2 {
		s.observe([]byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"read"}},{"functionCall":{"name":"mcp__box__read"}}]}}],"usageMetadata":{"thoughtsTokenCount":6}}`), &r)
	}
	if r.ReasoningTokens != 6 || r.ToolCalls != 2 || r.MCPCalls != 1 {
		t.Errorf("after usage: %+v", r)
	}
}

func TestResponseSignalsIgnoreExamples(t *testing.T) {
	var s responseSignals
	var r Record
	for _, data := range []string{
		`{"choices":[{"message":{"content":"{\"tool_calls\":[{\"function\":{\"name\":\"mcp__box__read\"}}],\"reasoning_content\":\"thought\"}","reasoning_content":null,"reasoning":"","reasoning_details":[],"tool_calls":[]}}]}`,
		`{"type":"response.output_text.delta","delta":"{\"type\":\"mcp_call\",\"reasoning_tokens\":30}"}`,
		`{"reasoning":{"effort":"high"},"output":[{"type":"message","content":[{"type":"output_text","text":"thinking about a tool_use"}]}]}`,
		`{"type":"message","content":[{"type":"text","text":"<think>not a signal</think>"},{"type":"tool_result","content":[{"type":"mcp_tool_use"}]}]}`,
		`{"error":{"message":"failed"},"choices":[{"message":{"function_call":{"name":"read"}}}]}`,
		`{"type":"response.failed","response":{"output":[{"type":"mcp_call"}]}}`,
		`{"response":{"error":{"message":"private"},"usage":{"output_tokens_details":{"reasoning_tokens":10}}}}`,
		`{"status":"failed","output":[{"type":"reasoning"}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0}]}}]`,
		`[DONE]`,
	} {
		s.observe([]byte(data), &r)
	}
	if !reflect.DeepEqual(r, Record{}) {
		t.Errorf("mistook answer text, settings or malformed data for activity: %+v", r)
	}
	r.Tools = true
	s.observe([]byte(`{"error":null,"usage":{"reasoning_tokens":4}}`), &r)
	if !r.Tools || r.ToolCalls != 0 || !r.Reasoning || r.ReasoningTokens != 4 {
		t.Errorf("usage overwrote earlier detection or implied a call: %+v", r)
	}
}

func TestResponseSignalsPrivacy(t *testing.T) {
	var r Record
	new(responseSignals).observe([]byte(`{
		"choices":[{"message":{"content":"private answer","reasoning":"private thought","tool_calls":[
			{"id":"private id","function":{"name":"mcp__private__name","arguments":"private argument"}},
			{"type":"mcp","name":"private name","server_url":"https://private.example/","output":"private result"}
		]}}],"usage":{"completion_tokens_details":{"reasoning_tokens":7}}
	}`), &r)
	if !reflect.DeepEqual(r, Record{Tools: true, ToolCalls: 2, MCPCalls: 2, Reasoning: true, ReasoningTokens: 7}) {
		t.Error("the record should contain counts and flags alone")
	}
}

package translate

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// As Codex 0.179 sends it, shortened.
const codex = `{"model":"coding","stream":true,"store":false,"instructions":"Be brief.","tool_choice":"auto","parallel_tool_calls":true,"reasoning":{"effort":"high","summary":"auto"},
"input":[
 {"type":"message","role":"developer","content":[{"type":"input_text","text":"You are Codex."}]},
 {"type":"message","role":"developer","content":[{"type":"input_text","text":"Skills."}]},
 {"type":"message","role":"user","content":[{"type":"input_text","text":"Fix <it>."}]},
 {"type":"reasoning","id":"rs_1","summary":[],"content":[{"type":"reasoning_text","text":"Look first."}],"encrypted_content":null},
 {"type":"message","role":"assistant","content":[{"type":"output_text","text":"Looking."}]},
 {"type":"function_call","call_id":"call_1","name":"exec_command","arguments":"{\"cmd\":\"ls\"}"},
 {"type":"function_call","call_id":"call_2","namespace":"goals","name":"create_goal","arguments":"{}"},
 {"type":"function_call_output","call_id":"call_1","output":"cart.py"},
 {"type":"function_call_output","call_id":"call_2","output":[{"type":"input_text","text":"made"}]},
 {"type":"custom_tool_call","call_id":"call_3","name":"apply_patch","input":"*** Begin"},
 {"type":"custom_tool_call_output","call_id":"call_3","output":"ok"},
 {"type":"message","role":"user","content":[{"type":"input_text","text":"See"},{"type":"input_image","image_url":"data:image/png;base64,AA"}]}],
"tools":[
 {"type":"function","name":"exec_command","description":"Runs","strict":false,"parameters":{"type":"object","properties":{"cmd":{"type":"string"}}}},
 {"type":"namespace","name":"goals","tools":[{"type":"function","name":"create_goal","parameters":{"type":"object","properties":{}}}]},
 {"type":"custom","name":"apply_patch","description":"Patches","format":{"type":"grammar","syntax":"lark","definition":"start: x"}},
 {"type":"web_search"}]}`

func TestFromResponses(t *testing.T) {
	body, tools, err := FromResponses([]byte(codex), "m")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Model    string
		Effort   string `json:"reasoning_effort"`
		Messages []struct {
			Role      string
			Content   any
			Reasoning string `json:"reasoning_content"`
			CallID    string `json:"tool_call_id"`
			Calls     []struct {
				ID       string
				Function struct{ Name, Arguments string }
			} `json:"tool_calls"`
		}
		Tools []struct{ Function struct{ Name string } }
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	var roles []string
	for _, m := range got.Messages {
		roles = append(roles, m.Role)
	}
	if r := strings.Join(roles, " "); r != "system user assistant tool tool assistant tool user" {
		t.Fatalf("roles: %s\n%s", r, body)
	}
	if s := got.Messages[0].Content; s != "Be brief.\n\nYou are Codex.\n\nSkills." {
		t.Errorf("system: %q", s)
	}
	a := got.Messages[2]
	if a.Reasoning != "Look first." || a.Content != "Looking." || len(a.Calls) != 2 || a.Calls[1].Function.Name != "goals__create_goal" || a.Calls[0].Function.Arguments != `{"cmd":"ls"}` {
		t.Errorf("assistant: %+v", a)
	}
	if c := got.Messages[5].Calls; len(c) != 1 || c[0].Function.Arguments != `{"input":"*** Begin"}` {
		t.Errorf("free-text call: %+v", c)
	}
	if _, parts := got.Messages[7].Content.([]any); !parts {
		t.Errorf("the picture was lost: %v", got.Messages[7].Content)
	}
	if len(got.Tools) != 3 || got.Effort != "high" || got.Model != "m" || !strings.Contains(string(body), "Fix <it>.") {
		t.Errorf("%s", body)
	}
	if n := tools.of("goals__create_goal"); n.namespace != "goals" || n.name != "create_goal" {
		t.Errorf("%+v", n)
	}
	if _, _, err := FromResponses([]byte(`{"previous_response_id":"resp_1","input":"hi"}`), "m"); !errors.Is(err, ErrKept) {
		t.Error("a conversation nobody kept was taken as a new one")
	}
}

func TestResponseStream(t *testing.T) {
	_, tools, _ := FromResponses([]byte(codex), "m")
	s := NewResponseStream("coding", tools)
	var out strings.Builder
	for _, d := range []string{
		`{"id":"1","choices":[{"delta":{"role":"assistant","content":""}}]}`,
		`{"choices":[{"delta":{"reasoning_content":"Hm"}}]}`,
		`{"choices":[{"delta":{"reasoning_content":"m."}}]}`,
		`{"choices":[{"delta":{"content":"On "}}]}`,
		`{"choices":[{"delta":{"content":"it."}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"goals__create_goal","arguments":"{\"a\""}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","function":{"name":"apply_patch","arguments":"{\"input\":\"*** Begin\\n\"}"}},{"index":0,"function":{"arguments":":1}"}}]}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":9,"prompt_tokens_details":{"cached_tokens":80}}}`,
		`[DONE]`,
	} {
		out.Write(s.Data([]byte(d)))
	}
	out.Write(s.End()) // the server closing after [DONE] adds nothing
	var kinds []string
	var last map[string]any
	number := 0.0
	for _, line := range strings.Split(out.String(), "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			last = nil
			if err := json.Unmarshal([]byte(data), &last); err != nil {
				t.Fatal(err, data)
			}
			if last["sequence_number"] != number {
				t.Errorf("event %v is numbered %v", number, last["sequence_number"])
			}
			number++
			kinds = append(kinds, strings.TrimPrefix(last["type"].(string), "response."))
		}
	}
	want := "created in_progress " +
		"output_item.added content_part.added reasoning_text.delta reasoning_text.delta reasoning_text.done content_part.done output_item.done " +
		"output_item.added content_part.added output_text.delta output_text.delta output_text.done content_part.done output_item.done " +
		"output_item.added function_call_arguments.delta function_call_arguments.done output_item.done " +
		"output_item.added custom_tool_call_input.delta custom_tool_call_input.done output_item.done completed"
	if got := strings.Join(kinds, " "); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	r := last["response"].(map[string]any)
	output := r["output"].([]any)
	call, free := output[2].(map[string]any), output[3].(map[string]any)
	if call["namespace"] != "goals" || call["name"] != "create_goal" || call["arguments"] != `{"a":1}` || call["call_id"] != "call_1" {
		t.Errorf("call: %v", call)
	}
	if free["type"] != "custom_tool_call" || free["input"] != "*** Begin\n" {
		t.Errorf("free-text call: %v", free)
	}
	if u := r["usage"].(map[string]any); u["input_tokens"] != 100.0 || u["total_tokens"] != 109.0 || u["input_tokens_details"].(map[string]any)["cached_tokens"] != 80.0 {
		t.Errorf("usage: %v", u)
	}
}

func TestToResponse(t *testing.T) {
	got, err := ToResponse([]byte(`{"choices":[{"finish_reason":"length","message":{"content":"Hel","reasoning":"Hm"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`), "coding", nil)
	if err != nil || !strings.Contains(string(got), `"status":"incomplete"`) || !strings.Contains(string(got), `"max_output_tokens"`) || !strings.Contains(string(got), `"text":"Hel"`) {
		t.Errorf("%v %s", err, got)
	}
}

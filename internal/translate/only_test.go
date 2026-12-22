package translate

import (
	"fmt"
	"strings"
	"testing"
)

type shelf map[string][]byte

func (s shelf) Keep(key string, items []byte) { s[key] = items }
func (s shelf) Kept(key string) []byte        { return s[key] }

const thinking = `[{"id":"rs_1","type":"reasoning","summary":[],"encrypted_content":"SEALED"},{"id":"msg_1","type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"Reading it.","annotations":[]}]},` +
	`{"id":"fc_1","type":"function_call","call_id":"call_abc","name":"read","arguments":"{\"path\":\"a b\",\"n\":1.50}"}]`

func has(t *testing.T, what, in string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(in, p) {
			t.Errorf("%s has no %s in %s", what, p, in)
		}
	}
}

func hasNot(t *testing.T, what, in string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(in, p) {
			t.Errorf("%s has %s in %s", what, p, in)
		}
	}
}

func TestAskingInResponses(t *testing.T) {
	a, err := ToResponses([]byte(`{"model":"x","stream":true,"stream_options":{"include_usage":true},"max_tokens":5,"temperature":0.2,"top_p":1,"stop":["a"],"seed":4,"reasoning_effort":"max","verbosity":"low",
		"response_format":{"type":"json_schema","json_schema":{"name":"out","schema":{"type":"object"},"strict":true}},
		"tools":[{"type":"function","function":{"name":"read","description":"Reads","parameters":{"type":"object","properties":{"p":{"type":"string"}}}}},{"type":"function","function":{"name":"now"}}],
		"tool_choice":{"type":"function","function":{"name":"read"}},"parallel_tool_calls":false,
		"messages":[{"role":"system","content":"Be brief."},{"role":"developer","content":"Be kind."},{"role":"user","content":[{"type":"text","text":"What is this?"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AA","detail":"low"}},{"type":"file","file":{"filename":"a.pdf","file_data":"data:application/pdf;base64,BB"}}]},
		{"role":"assistant","content":"Looking.","reasoning_content":"hm","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read","arguments":"{\"p\":\"x\"}"}}]},{"role":"tool","tool_call_id":"call_1","content":"seen"},{"role":"system","content":"Hurry."}]}`), "gpt-5.3-codex", nil)
	if err != nil || !a.Usage || a.Recalled {
		t.Fatalf("%+v %v", a, err)
	}
	got := string(a.Body)
	has(t, "the request", got, `"model":"gpt-5.3-codex"`, `"store":false`, `"include":["reasoning.encrypted_content"]`, `"stream":true`, `"max_output_tokens":16`, `"reasoning":{"effort":"xhigh"}`, `"instructions":"Be brief.\n\nBe kind."`,
		`{"text":"What is this?","type":"input_text"}`, `{"detail":"low","image_url":"data:image/png;base64,AA","type":"input_image"}`, `{"file_data":"data:application/pdf;base64,BB","filename":"a.pdf","type":"input_file"}`,
		`{"content":[{"text":"Looking.","type":"output_text"}],"role":"assistant","type":"message"},{"arguments":"{\"p\":\"x\"}","call_id":"call_1","name":"read","type":"function_call"},{"call_id":"call_1","output":"seen","type":"function_call_output"},{"content":[{"text":"Hurry.","type":"input_text"}],"role":"developer","type":"message"}`,
		`"description":"Reads","name":"read"`, `{"name":"now","parameters":{"properties":{},"type":"object"},"strict":false,"type":"function"}`, `"tool_choice":{"name":"read","type":"function"}`, `"parallel_tool_calls":false`,
		`"verbosity":"low"`, `"format":{"name":"out","schema":{"type":"object"},"strict":true,"type":"json_schema"}`)
	hasNot(t, "the request", got, "temperature", "top_p", `"stop"`, "seed", "hm", "stream_options", "messages")

	if _, err := ToResponses([]byte(`{"n":2,"messages":[]}`), "x", nil); err != ErrOne {
		t.Errorf("two answers at once: %v", err)
	}
	a, _ = ToResponses([]byte(`{"messages":[{"role":"system","content":"Say hello."}]}`), "x", nil)
	has(t, "a request with only a system message", string(a.Body), `"input":[{"content":[{"text":"Say hello.","type":"input_text"}],"role":"developer"`)
	long := strings.Repeat("x", 80)
	a, _ = ToResponses(fmt.Appendf(nil, `{"messages":[{"role":"assistant","tool_calls":[{"id":%q,"function":{"name":"f","arguments":""}}]},{"role":"tool","tool_call_id":%q,"content":[{"type":"image_url","image_url":{"url":"https://x/y.png"}}]}]}`, long, long), "x", nil)
	hasNot(t, "a call with a long id", string(a.Body), long)
	has(t, "a picture that a tool gave", string(a.Body), `"output":[{"image_url":"https://x/y.png","type":"input_image"}]`, `"arguments":"{}"`)
	if id := callID(long); strings.Count(string(a.Body), id) != 2 || len(id) > 64 {
		t.Errorf("the call and its result aren't one: %s", a.Body)
	}
}

func TestAResponseAsAChat(t *testing.T) {
	kept := shelf{}
	out, err := FromResponse([]byte(`{"id":"resp_9","status":"completed","error":null,"output":`+thinking+`,"usage":{"input_tokens":50,"input_tokens_details":{"cached_tokens":40},"output_tokens":9,"output_tokens_details":{"reasoning_tokens":4}}}`), "codex", kept)
	if err != nil {
		t.Fatal(err)
	}
	has(t, "the answer", string(out), `"id":"chatcmpl-9"`, `"content":"Reading it."`, `"tool_calls":[{"function":{"arguments":"{\"path\":\"a b\",\"n\":1.50}","name":"read"},"id":"call_abc","type":"function"}]`, `"finish_reason":"tool_calls"`,
		`"prompt_tokens":50`, `"cached_tokens":40`, `"completion_tokens":9`, `"reasoning_tokens":4`, `"model":"codex"`)
	hasNot(t, "the answer", string(out), "SEALED")

	// What it wrote goes back word for word, unless it has been changed since.
	back := func(text, args, id string) string {
		a, err := ToResponses(fmt.Appendf(nil, `{"messages":[{"role":"user","content":"Hi"},{"role":"assistant","content":%q,"tool_calls":[{"id":%q,"type":"function","function":{"name":"read","arguments":%q}}]},{"role":"tool","tool_call_id":%q,"content":"seen"}]}`, text, id, args, id), "codex", kept)
		if err != nil {
			t.Fatal(err)
		}
		if a.Recalled != strings.Contains(string(a.Body), "SEALED") {
			t.Errorf("recalled is %v for %s", a.Recalled, a.Body)
		}
		return string(a.Body)
	}
	const args = `{"path":"a b","n":1.50}`
	has(t, "the same again", back("Reading it.", args, "call_abc"), `"encrypted_content":"SEALED"`, `"phase":"commentary"`, `"call_id":"call_abc","output":"seen"`)
	has(t, "the same with other spacing", back(" Reading  it.\n", `{ "n": 1.50, "path": "a b" }`, "call_abc"), "SEALED")
	hasNot(t, "other words", back("Not reading it.", args, "call_abc"), "SEALED")
	hasNot(t, "another argument", back("Reading it.", `{"path":"[removed]","n":1.50}`, "call_abc"), "SEALED", `a b`)
	hasNot(t, "another call", back("Reading it.", args, "call_abd"), "SEALED")

	// An answer without a call is known by its words.
	FromResponse([]byte(`{"status":"completed","output":[{"type":"reasoning","encrypted_content":"ALSO"},{"type":"message","content":[{"type":"output_text","text":"Done."}]}]}`), "codex", kept)
	a, _ := ToResponses([]byte(`{"messages":[{"role":"assistant","content":"Done."},{"role":"user","content":"Thanks"}]}`), "codex", kept)
	has(t, "a finished turn", string(a.Body), "ALSO")

	for body, want := range map[string]string{
		`{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[]}`:                  `"finish_reason":"length"`,
		`{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[]}`:                     `"finish_reason":"content_filter"`,
		`{"status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"I can't."}]}]}`: `"content":"I can't."`,
	} {
		out, _ := FromResponse([]byte(body), "codex", nil)
		has(t, body, string(out), want)
	}
	if _, err := FromResponse([]byte(`{"status":"failed","error":{"code":"server_error","message":"It fell over."}}`), "codex", nil); err != Failure("It fell over.") {
		t.Errorf("a failed one: %v", err)
	}
}

func TestAStreamedResponseAsAChat(t *testing.T) {
	events := []string{
		`{"type":"response.created","response":{"id":"resp_9","status":"in_progress","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1"}}`,
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"summary_index":0,"delta":"One"}`,
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"summary_index":1,"delta":"Two"}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"msg_1"}}`,
		`{"type":"response.output_text.delta","output_index":1,"content_index":0,"delta":"Reading"}`,
		`{"type":"response.output_text.delta","output_index":1,"content_index":0,"delta":" it."}`,
		`{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","call_id":"call_abc","name":"read","arguments":""}}`,
		`{"type":"response.output_item.added","output_index":3,"item":{"type":"function_call","call_id":"call_def","name":"now","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":2,"delta":"{\"path\":"}`,
		`{"type":"response.function_call_arguments.delta","output_index":2,"delta":"1}"}`,
		`{"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","call_id":"call_abc","name":"read","arguments":"{\"path\":1}"}}`,
		`{"type":"response.output_item.done","output_index":3,"item":{"type":"function_call","call_id":"call_def","name":"now","arguments":"{}"}}`,
		`{"type":"response.completed","response":{"id":"resp_9","status":"completed","output":` + thinking + `,"usage":{"input_tokens":50,"output_tokens":9}}}`,
		`{"type":"response.output_text.delta","output_index":9,"delta":"after the end"}`,
	}
	kept := shelf{}
	pour := func(s Events, events []string) string {
		var out strings.Builder
		for _, e := range events {
			out.Write(s.Data([]byte(e)))
		}
		out.Write(s.End())
		return out.String()
	}
	got := pour(NewOnlyStream("codex", true, kept), events)
	has(t, "the stream", got, `"delta":{"reasoning_content":"One"}`, `"delta":{"reasoning_content":"\n\nTwo"}`, `"delta":{"content":"Reading"}`, `"delta":{"content":" it."}`,
		`"tool_calls":[{"function":{"arguments":"","name":"read"},"id":"call_abc","index":0,"type":"function"}]`, `"id":"call_def","index":1`,
		`"tool_calls":[{"function":{"arguments":"{\"path\":"},"index":0}]`, `"tool_calls":[{"function":{"arguments":"{}"},"index":1}]`, `"finish_reason":"tool_calls"`, `"prompt_tokens":50`)
	hasNot(t, "the stream", got, "SEALED", "after the end", `"arguments":"{\"path\":1}"`)
	if !strings.HasSuffix(got, "data: [DONE]\n\n") || strings.Count(got, "[DONE]") != 1 {
		t.Errorf("it ends with %s", got[len(got)-80:])
	}
	if kept["call_abc"] == nil {
		t.Error("what it wrote wasn't kept")
	}

	// And on to a tool that speaks Claude's.
	got = pour(Through(NewOnlyStream("codex", true, nil), NewStream("codex")), events)
	has(t, "Claude's stream", got, "event: message_start", `"thinking":"One"`, `"text":"Reading"`, `"name":"read"`, `"partial_json":"{\"path\":1}"`, `"stop_reason":"tool_use"`, "event: message_stop")

	got = pour(NewOnlyStream("codex", false, nil), []string{events[0], `{"type":"response.failed","response":{"error":{"message":"It fell over."}}}`})
	has(t, "a failure", got, `"error":{"message":"It fell over."`)
	hasNot(t, "a failure", got, "[DONE]", "finish_reason\":\"stop")
	got = pour(NewOnlyStream("codex", false, nil), []string{events[0], events[5], `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`})
	has(t, "one cut short", got, `"finish_reason":"length"`)
	hasNot(t, "one whose usage nobody asked for", got, "prompt_tokens")
}

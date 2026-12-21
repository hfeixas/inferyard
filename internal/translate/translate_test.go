package translate

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func same(t *testing.T, got []byte, want string) {
	t.Helper()
	var a, b any
	if err := json.Unmarshal(got, &a); err != nil {
		t.Fatalf("%v in %s", err, got)
	}
	json.Unmarshal([]byte(want), &b)
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	if !bytes.Equal(x, y) {
		t.Errorf("\n got %s\nwant %s", x, y)
	}
}

func TestRequest(t *testing.T) {
	got, err := Request([]byte(`{"model":"x","max_tokens":100,"stream":true,"system":[{"type":"text","text":"Be brief."}],
	 "tools":[{"name":"Read","description":"Reads","input_schema":{"type":"object"}},{"type":"web_search_20250305","name":"web_search"}],"tool_choice":{"type":"any","disable_parallel_tool_use":true},
	 "messages":[{"role":"user","content":"Look"},
	  {"role":"assistant","content":[{"type":"thinking","thinking":"hm","signature":"s"},{"type":"text","text":"Reading"},{"type":"tool_use","id":"call_1","name":"Read","input":{"n":12345678901234567890,"p":"<a>"}}]},
	  {"role":"user","content":[{"type":"text","text":"and this"},{"type":"tool_result","tool_use_id":"call_1","is_error":true,"content":[{"type":"text","text":"no file"}]},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"QQ=="}}]}]}`), "real")
	if err != nil {
		t.Fatal(err)
	}
	same(t, got, `{"model":"real","max_tokens":100,"stream":true,"stream_options":{"include_usage":true},"tool_choice":"required","parallel_tool_calls":false,
	 "tools":[{"type":"function","function":{"name":"Read","description":"Reads","parameters":{"type":"object"}}}],
	 "messages":[{"role":"system","content":"Be brief."},{"role":"user","content":"Look"},
	  {"role":"assistant","content":"Reading","reasoning_content":"hm","tool_calls":[{"id":"call_1","type":"function","function":{"name":"Read","arguments":"{\"n\":12345678901234567890,\"p\":\"<a>\"}"}}]},
	  {"role":"tool","tool_call_id":"call_1","content":"Error: no file"},
	  {"role":"user","content":[{"type":"text","text":"and this"},{"type":"image_url","image_url":{"url":"data:image/png;base64,QQ=="}}]}]}`)
}

func TestStream(t *testing.T) {
	s := NewStream("m")
	var out bytes.Buffer
	for _, d := range []string{
		`{"id":"c1","choices":[{"delta":{"role":"assistant","reasoning_content":"think"}}]}`,
		`{"choices":[{"delta":{"content":"Hello"}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"Read","arguments":"{\"p\":"}},{"index":1,"id":"b","function":{"name":"Edit","arguments":""}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":8}}}`, `[DONE]`, `{"choices":[{"delta":{"content":"late"}}]}`,
	} {
		out.Write(s.Data([]byte(d)))
	}
	var kinds []string
	opened, closed := 0, 0
	for _, line := range strings.Split(out.String(), "\n") {
		if k, ok := strings.CutPrefix(line, "event: "); ok {
			kinds = append(kinds, k)
			if k == "content_block_start" {
				opened++
			}
			if k == "content_block_stop" {
				closed++
			}
			if opened-closed > 1 {
				t.Fatal("two blocks open at once")
			}
		}
	}
	all := out.String()
	if kinds[0] != "message_start" || kinds[len(kinds)-1] != "message_stop" || opened != 4 || closed != 4 {
		t.Errorf("events: %v", kinds)
	}
	for _, want := range []string{`"thinking":"think"`, `"text":"Hello"`, `"partial_json":"{\"p\":1}"`, `"id":"b"`, `"stop_reason":"tool_use"`, `"cache_read_input_tokens":8`, `"input_tokens":2`, `"output_tokens":5`} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(all, "late") {
		t.Error("something was said after the end")
	}
}

func TestIDs(t *testing.T) {
	line := []byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"Read","arguments":"{\"id\": \"call_1\"}"}}]}}]}`)
	mark := NewMark()
	one, two := UniqueIDs(line, mark), UniqueIDs(line, NewMark())
	if bytes.Equal(one, line) || bytes.Equal(one, two) {
		t.Fatal("the same id came out twice")
	}
	if !bytes.Equal(one, UniqueIDs(line, mark)) {
		t.Error("an id changed between two pieces of one answer")
	}
	if !bytes.Contains(one, []byte(`{\"id\": \"call_1\"}`)) {
		t.Error("a tool's own arguments were changed")
	}
	if !bytes.Equal(OwnIDs(one), line) {
		t.Errorf("not turned back: %s", OwnIDs(one))
	}
	good := []byte(`{"tool_calls":[{"id":"call_abcDEF123456"}]}`)
	if !bytes.Equal(UniqueIDs(good, mark), good) {
		t.Error("an id that was already unique was changed")
	}
	kimi := []byte(`{"tool_calls":[{"id":"functions.read_file:0"}]}`)
	if got := UniqueIDs(kimi, mark); bytes.Equal(got, kimi) || !bytes.Equal(OwnIDs(got), kimi) {
		t.Errorf("Kimi's ids: %s", got)
	}
}

func TestErrors(t *testing.T) {
	if got := Error("messages", 400, []byte(`{"error":{"message":"This model's maximum context length is 1000 tokens"}}`)); !strings.Contains(string(got), "prompt is too long") {
		t.Errorf("Claude Code won't shorten the conversation: %s", got)
	}
	if got := Error("chat", 503, []byte(`busy`)); !strings.Contains(string(got), `"busy"`) || !strings.Contains(string(got), "server_error") {
		t.Errorf("got %s", got)
	}
}

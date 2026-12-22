package translate

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestToMessages(t *testing.T) {
	got, usage, err := ToMessages([]byte(`{"model":"x","stream":true,"stream_options":{"include_usage":true},"max_completion_tokens":900,"temperature":0.2,"top_p":0.9,"stop":["END"," \n"],"reasoning_effort":"minimal","user":"someone",
	 "response_format":{"type":"json_schema","json_schema":{"name":"r","strict":true,"schema":{"type":"object"}}},
	 "tools":[{"type":"function","function":{"name":"read","description":"Reads","parameters":{"type":"object","properties":{"p":{"type":"string"}}},"strict":true}},{"type":"function","function":{"name":"now"}}],
	 "tool_choice":"required","parallel_tool_calls":false,
	 "messages":[{"role":"system","content":"Be brief."},{"role":"developer","content":[{"type":"text","text":"No lists."}]},
	  {"role":"user","content":[{"type":"text","text":"Look"},{"type":"image_url","image_url":{"url":"data:image/png;base64,QQ==","detail":"low"}},{"type":"image_url","image_url":{"url":"https://a.b/c.png"}},{"type":"file","file":{"filename":"a.pdf","file_data":"data:application/pdf;base64,QQ=="}}]},
	  {"role":"assistant","content":"","reasoning_content":"hm","tool_calls":[{"id":"functions.read:0","type":"function","function":{"name":"read","arguments":"{\"n\":12345678901234567890}"}},{"id":"b","type":"function","function":{"name":"now","arguments":""}}]},
	  {"role":"tool","tool_call_id":"functions.read:0","content":"no file"},{"role":"tool","tool_call_id":"b","content":""},
	  {"role":"user","content":"Go on"}]}`), "claude-opus-5-6", 0)
	if err != nil || !usage {
		t.Fatal(usage, err)
	}
	// Its results come right after the calls, in one turn. Sampling is left out for a Claude model, which would refuse it.
	same(t, got, `{"model":"claude-opus-5-6","stream":true,"max_tokens":900,"stop_sequences":["END"],"output_config":{"effort":"low","format":{"type":"json_schema","schema":{"type":"object"}}},
	 "tools":[{"name":"read","description":"Reads","input_schema":{"type":"object","properties":{"p":{"type":"string"}}}},{"name":"now","input_schema":{"type":"object","properties":{}}}],
	 "tool_choice":{"type":"any","disable_parallel_tool_use":true},
	 "system":[{"type":"text","text":"Be brief."},{"type":"text","text":"No lists.","cache_control":{"type":"ephemeral"}}],
	 "messages":[{"role":"user","content":[{"type":"text","text":"Look"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"QQ=="}},{"type":"image","source":{"type":"url","url":"https://a.b/c.png"}},{"type":"document","title":"a.pdf","source":{"type":"base64","media_type":"application/pdf","data":"QQ=="}}]},
	  {"role":"assistant","content":[{"type":"tool_use","id":"functions_read_0","name":"read","input":{"n":12345678901234567890}},{"type":"tool_use","id":"b","name":"now","input":{}}]},
	  {"role":"user","content":[{"type":"tool_result","tool_use_id":"functions_read_0","content":[{"type":"text","text":"no file"}]},{"type":"tool_result","tool_use_id":"b"},{"type":"text","text":"Go on","cache_control":{"type":"ephemeral"}}]}]}`)

	// One question alone isn't kept, a model that isn't Claude's gets its settings, and an answer's length must be said.
	for _, c := range []struct {
		context int
		most    string
	}{{0, "64000"}, {32768, "16384"}, {1000000, "64000"}} {
		got, usage, _ = ToMessages([]byte(`{"messages":[{"role":"user","content":"Hi"}],"temperature":0.2,"stop":"x","response_format":{"type":"json_object"},"tool_choice":"auto"}`), "qwen4", c.context)
		same(t, got, `{"model":"qwen4","max_tokens":`+c.most+`,"temperature":0.2,"stop_sequences":["x"],"messages":[{"role":"user","content":[{"type":"text","text":"Hi"}]}]}`)
	}
	if usage {
		t.Error("nobody asked for the usage")
	}
	if _, _, err := ToMessages([]byte(`{"n":2,"messages":[]}`), "m", 0); !errors.Is(err, ErrOne) {
		t.Error("two answers at once:", err)
	}
}

// The second turn of a real conversation, as opencode 2.5.1 sends it, with its prompt and all but one tool cut short.
func TestOpencodesRequest(t *testing.T) {
	got, usage, err := ToMessages([]byte(`{"model":"coding","stream":true,"stream_options":{"include_usage":true},"max_completion_tokens":32000,
	 "messages":[{"role":"system","content":"You are an AI agent"},{"role":"user","content":"Read prices.py"},
	  {"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read","arguments":"{\"path\":\"prices.py\"}"}}]},
	  {"role":"tool","tool_call_id":"call_1","content":"Read file prices.py, lines 1-1\n1: x = 1"}],
	 "tools":[{"type":"function","function":{"name":"read","description":"Read a file","parameters":{"type":"object","properties":{"path":{"type":"string"}}},"strict":false}}]}`), "claude-sonnet-5-6", 1000000)
	if err != nil || !usage {
		t.Fatal(usage, err)
	}
	same(t, got, `{"model":"claude-sonnet-5-6","stream":true,"max_tokens":32000,
	 "system":[{"type":"text","text":"You are an AI agent","cache_control":{"type":"ephemeral"}}],
	 "tools":[{"name":"read","description":"Read a file","input_schema":{"type":"object","properties":{"path":{"type":"string"}}}}],
	 "messages":[{"role":"user","content":[{"type":"text","text":"Read prices.py"}]},{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"read","input":{"path":"prices.py"}}]},
	  {"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":[{"type":"text","text":"Read file prices.py, lines 1-1\n1: x = 1"}],"cache_control":{"type":"ephemeral"}}]}]}`)
}

func TestFromMessage(t *testing.T) {
	got, err := FromMessage([]byte(`{"id":"msg_1","type":"message","content":[{"type":"thinking","thinking":"hm","signature":"s"},{"type":"text","text":"Reading"},{"type":"tool_use","id":"toolu_1","name":"read","input":{"p":"<a>"}},{"type":"tool_use","id":"toolu_2","name":"now","input":{}}],
	 "stop_reason":"tool_use","usage":{"input_tokens":10,"cache_read_input_tokens":80,"cache_creation_input_tokens":5,"output_tokens":7}}`), "coding")
	if err != nil {
		t.Fatal(err)
	}
	var said map[string]any
	json.Unmarshal(got, &said)
	delete(said, "created")
	got, _ = json.Marshal(said)
	same(t, got, `{"id":"chatcmpl-1","object":"chat.completion","model":"coding","usage":{"prompt_tokens":95,"completion_tokens":7,"total_tokens":102,"prompt_tokens_details":{"cached_tokens":80}},
	 "choices":[{"index":0,"logprobs":null,"finish_reason":"tool_calls","message":{"role":"assistant","content":"Reading","reasoning_content":"hm","tool_calls":[{"id":"toolu_1","type":"function","function":{"name":"read","arguments":"{\"p\":\"<a>\"}"}},{"id":"toolu_2","type":"function","function":{"name":"now","arguments":"{}"}}]}}]}`)
	for stop, want := range map[string]string{"end_turn": "stop", "max_tokens": "length", "refusal": "content_filter", "model_context_window_exceeded": "length", "something_new": "stop"} {
		if got, _ := FromMessage([]byte(`{"stop_reason":"`+stop+`"}`), "m"); !strings.Contains(string(got), `"finish_reason":"`+want+`"`) || !strings.Contains(string(got), `"content":""`) {
			t.Errorf("%s: %s", stop, got)
		}
	}
}

// The events are those Anthropic's documentation shows for a request with a tool.
const weather = `{"type":"message_start","message":{"id":"msg_014p7gG3wDgGV9EUtLvnow3U","type":"message","role":"assistant","model":"claude-opus-5","stop_sequence":null,"usage":{"input_tokens":472,"cache_read_input_tokens":28,"output_tokens":2},"content":[],"stop_reason":null}}
{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}
{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":""}}
{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Weather."}}
{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"EqQB"}}
{"type":"content_block_stop","index":0}
{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}
{"type":"ping"}
{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Okay"}}
{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":","}}
{"type":"content_block_stop","index":1}
{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_01T1x1fJ34qAmk2tNTrN7Up6","name":"get_weather","input":{}}}
{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":""}}
{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"location\":"}}
{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":" \"San Francisco, CA\"}"}}
{"type":"content_block_stop","index":2}
{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu_2","name":"now","input":{}}}
{"type":"content_block_stop","index":3}
{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":89}}
{"type":"message_stop"}`

// read is what a client of the chat API makes of a stream.
func read(t *testing.T, stream []byte) (text, thought, finish string, calls []string, usage obj, done bool) {
	t.Helper()
	for _, line := range strings.Split(string(stream), "\n") {
		data, is := strings.CutPrefix(line, "data: ")
		if !is {
			continue
		}
		if data == "[DONE]" {
			done = true
			continue
		}
		c, err := decode([]byte(data))
		if err != nil {
			t.Fatalf("%v in %s", err, data)
		}
		if u := asObj(c["usage"]); u != nil {
			usage = u
		}
		for _, choice := range asList(c["choices"]) {
			d := asObj(choice["delta"])
			text, thought, finish = text+str(d["content"]), thought+str(d["reasoning_content"]), first(str(choice["finish_reason"]), finish)
			for _, call := range asList(d["tool_calls"]) {
				at, fn := num(call["index"]), asObj(call["function"])
				if at == len(calls) {
					calls = append(calls, str(call["id"])+" "+str(fn["name"])+" ")
				}
				calls[at] += str(fn["arguments"])
			}
		}
	}
	return
}

func play(s Events, events string) []byte {
	var out bytes.Buffer
	for _, d := range strings.Split(events, "\n") {
		out.Write(s.Data([]byte(d)))
	}
	out.Write(s.End())
	return out.Bytes()
}

func TestChatStream(t *testing.T) {
	text, thought, finish, calls, usage, done := read(t, play(NewChatStream("coding", true), weather))
	if text != "Okay," || thought != "Weather." || finish != "tool_calls" || !done || num(usage["prompt_tokens"]) != 500 || num(usage["completion_tokens"]) != 89 || num(asObj(usage["prompt_tokens_details"])["cached_tokens"]) != 28 {
		t.Errorf("%q %q %q %v %v", text, thought, finish, usage, done)
	}
	if want := `toolu_01T1x1fJ34qAmk2tNTrN7Up6 get_weather {"location": "San Francisco, CA"}|toolu_2 now {}`; strings.Join(calls, "|") != want {
		t.Errorf("calls %q", calls)
	}
	if _, _, _, _, usage, _ := read(t, play(NewChatStream("m", false), weather)); usage != nil {
		t.Error("usage that nobody asked for")
	}
	// A call that a limit cut off isn't made to look whole.
	cut := strings.Split(weather, "\n")
	_, _, finish, calls, _, _ = read(t, play(NewChatStream("m", false), strings.Join(cut[:17], "\n")+`
{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":89}}
{"type":"message_stop"}`))
	if finish != "length" || !strings.HasSuffix(calls[1], "now ") {
		t.Errorf("%s %q", finish, calls)
	}
	// An error says what the server said, once.
	got := string(play(NewChatStream("m", false), `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`))
	if strings.Count(got, "Overloaded") != 1 || strings.Contains(got, "finish_reason") {
		t.Error(got)
	}
}

// Codex, and a server that speaks only Claude's API: there and back through both translations.
func TestThroughBoth(t *testing.T) {
	got := string(play(Through(NewChatStream("coding", true), NewResponseStream("coding", Tools{"now": {name: "now", free: true}})), weather))
	last := got[strings.LastIndex(got, "event: "):]
	for _, want := range []string{"response.completed", `"input_tokens":500`, `"text":"Okay,"`, `"type":"custom_tool_call"`, `\"San Francisco, CA\"`} {
		if !strings.Contains(last, want) {
			t.Errorf("no %s in %s", want, last)
		}
	}
	if n := strings.Count(got, "event: response.completed"); n != 1 {
		t.Errorf("ended %d times", n)
	}
	chat, _, err := FromResponses([]byte(`{"instructions":"Be brief.","input":"Hi","stream":true,"reasoning":{"effort":"high"},"max_output_tokens":50}`), "m")
	if err != nil {
		t.Fatal(err)
	}
	body, usage, err := ToMessages(chat, "claude-x", 0)
	if err != nil || !usage {
		t.Fatal(usage, err)
	}
	same(t, body, `{"model":"claude-x","max_tokens":50,"stream":true,"output_config":{"effort":"high"},"system":[{"type":"text","text":"Be brief."}],"messages":[{"role":"user","content":[{"type":"text","text":"Hi"}]}]}`)
	if got := string(play(Through(NewChatStream("m", false), NewResponseStream("m", nil)), `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`)); !strings.Contains(got, "response.failed") || !strings.Contains(got, "Overloaded") {
		t.Error(got)
	}
}

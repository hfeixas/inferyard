package translate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"time"
)

// Some models answer only in OpenAI's Responses API: its codex and pro ones. This is for the tools that speak chat, and
// through chat for those that speak anything else.

// Memory keeps what a model wrote until its conversation comes back. These models think in secret and give their
// thoughts sealed, to be handed back at the next turn. Chat has no place for them, so without this a model would start
// thinking from nothing after every tool it used.
type Memory interface {
	Keep(key string, items []byte)
	Kept(key string) []byte
}

// Failure is what a server says went wrong, in an answer that looks like a good one.
type Failure string

func (f Failure) Error() string { return string(f) }

// Asking is a chat completion request made into one for the Responses API.
type Asking struct {
	Body     []byte
	Usage    bool // the client wants the usage of a streamed answer
	Recalled bool // it has something from the memory in it
}

// ToResponses makes a chat completion request into one for the Responses API. The memory may be nil.
func ToResponses(body []byte, model string, memory Memory) (a Asking, err error) {
	in, err := decode(body)
	if err != nil {
		return a, err
	}
	if num(in["n"]) > 1 {
		return a, ErrOne
	}
	var opening []string
	items := []any{}
	say := func(role string, parts []any) {
		if len(parts) > 0 {
			items = append(items, obj{"type": "message", "role": role, "content": parts})
		}
	}
	for _, m := range asList(in["messages"]) {
		switch str(m["role"]) {
		case "system", "developer":
			if text := textOf(m["content"]); text != "" && len(items) == 0 {
				opening = append(opening, text)
			} else if text != "" {
				say("developer", []any{obj{"type": "input_text", "text": text}})
			}
		case "assistant":
			if own := recall(memory, m); own != nil {
				items, a.Recalled = append(items, own...), true
				continue
			}
			if text := textOf(m["content"]); text != "" {
				say("assistant", []any{obj{"type": "output_text", "text": text}})
			}
			for _, c := range asList(m["tool_calls"]) {
				fn := asObj(c["function"])
				items = append(items, obj{"type": "function_call", "call_id": callID(c["id"]), "name": str(fn["name"]), "arguments": first(str(fn["arguments"]), "{}")})
			}
		case "tool":
			var output any = textOf(m["content"])
			if parts := partsOf(m["content"]); hasPicture(parts) {
				output = parts
			}
			items = append(items, obj{"type": "function_call_output", "call_id": callID(m["tool_call_id"]), "output": output})
		default:
			say("user", partsOf(m["content"]))
		}
	}
	// This API keeps every conversation unless told not to, and nobody here asked for that.
	out := obj{"model": model, "store": false, "include": []any{"reasoning.encrypted_content"}}
	if text := strings.Join(opening, "\n\n"); text != "" && len(items) > 0 {
		out["instructions"] = text
	} else if text != "" { // it wants something to answer
		say("developer", []any{obj{"type": "input_text", "text": text}})
	}
	out["input"] = items
	if in["stream"] == true {
		out["stream"] = true
		a.Usage = asObj(in["stream_options"])["include_usage"] == true
	}
	for _, name := range []string{"max_tokens", "max_completion_tokens"} {
		if n := num(in[name]); n > 0 {
			out["max_output_tokens"] = max(n, 16) // the least it takes
		}
	}
	// Temperature and the like are left out: these models refuse a request that sets them, and many tools always do.
	if effort := str(in["reasoning_effort"]); effort != "" {
		if effort == "max" { // Claude's word for it
			effort = "xhigh"
		}
		out["reasoning"] = obj{"effort": effort}
	}
	text := obj{}
	if v := str(in["verbosity"]); v != "" {
		text["verbosity"] = v
	}
	switch f := asObj(in["response_format"]); f["type"] {
	case "json_object":
		text["format"] = obj{"type": "json_object"}
	case "json_schema":
		format := obj{"type": "json_schema"}
		for k, v := range asObj(f["json_schema"]) {
			format[k] = v
		}
		format["name"] = first(str(format["name"]), "answer")
		text["format"] = format
	}
	if len(text) > 0 {
		out["text"] = text
	}
	tools := []any{}
	for _, t := range asList(in["tools"]) {
		fn := asObj(t["function"])
		if t["type"] != "function" || fn == nil {
			continue
		}
		// Unlike chat, this API takes a schema as strict unless told otherwise, and then refuses most of them.
		tool := obj{"type": "function", "name": str(fn["name"]), "parameters": fn["parameters"], "strict": fn["strict"] == true}
		if asObj(fn["parameters"]) == nil {
			tool["parameters"] = obj{"type": "object", "properties": obj{}}
		}
		if d := str(fn["description"]); d != "" {
			tool["description"] = d
		}
		tools = append(tools, tool)
	}
	if len(tools) > 0 {
		out["tools"] = tools
		switch c := in["tool_choice"].(type) {
		case string:
			out["tool_choice"] = c
		case obj:
			if name := str(asObj(c["function"])["name"]); name != "" {
				out["tool_choice"] = obj{"type": "function", "name": name}
			}
		}
		if v, ok := in["parallel_tool_calls"].(bool); ok {
			out["parallel_tool_calls"] = v
		}
	}
	a.Body = encode(out)
	return a, nil
}

// partsOf is what a person said, or a tool gave, in the form of the Responses API.
func partsOf(content any) []any {
	out := []any{}
	for _, p := range asList(content) {
		switch p["type"] {
		case "text":
			if t := str(p["text"]); t != "" {
				out = append(out, obj{"type": "input_text", "text": t})
			}
		case "image_url":
			picture := obj{"type": "input_image", "image_url": first(str(asObj(p["image_url"])["url"]), str(p["image_url"]))}
			if d := str(asObj(p["image_url"])["detail"]); d != "" {
				picture["detail"] = d
			}
			out = append(out, picture)
		case "file":
			file := obj{"type": "input_file"}
			for _, name := range []string{"filename", "file_data", "file_id"} {
				if v := str(asObj(p["file"])[name]); v != "" {
					file[name] = v
				}
			}
			out = append(out, file)
		case "input_audio":
			out = append(out, obj{"type": "input_text", "text": "[a recording]"})
		}
	}
	return out
}

func hasPicture(parts []any) bool {
	for _, p := range parts {
		if asObj(p)["type"] == "input_image" {
			return true
		}
	}
	return false
}

// callID is a call's id at a length this API takes. A call and its result come out the same.
func callID(id any) string {
	s := str(id)
	if len(s) <= 64 {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	return "call_" + hex.EncodeToString(sum[:16])
}

// written is an answer: its text, what it thought as far as it says, and its calls in the form of chat.
func written(output any) (text, thought string, called []any) {
	var texts, thoughts []string
	for _, item := range asList(output) {
		switch item["type"] {
		case "message":
			if t := inputText(item["content"]); t != "" {
				texts = append(texts, t)
			}
		case "reasoning":
			for _, key := range []string{"summary", "content"} {
				for _, p := range asList(item[key]) {
					if t := str(p["text"]); t != "" {
						thoughts = append(thoughts, t)
					}
				}
			}
		case "function_call":
			called = append(called, obj{"id": orNew(str(item["call_id"])), "type": "function",
				"function": obj{"name": str(item["name"]), "arguments": first(str(item["arguments"]), "{}")}})
		}
	}
	return strings.Join(texts, "\n\n"), strings.Join(thoughts, "\n\n"), called
}

// keyFor is what an answer is found by when it comes back: its first call, or else its words.
func keyFor(text string, called []obj) string {
	if len(called) > 0 {
		return callID(called[0]["id"])
	}
	sum := sha256.Sum256([]byte(bare(text)))
	return hex.EncodeToString(sum[:])
}

// bare is text without its spacing, which some tools tidy up.
func bare(text string) string { return strings.Join(strings.Fields(text), " ") }

func remember(memory Memory, output any) {
	text, _, called := written(output)
	if memory != nil && (text != "" || len(called) > 0) {
		memory.Keep(keyFor(text, asList(called)), encode(output))
	}
}

// recall is an answer as the model itself wrote it, if this is that answer still: a tool may have changed it since.
func recall(memory Memory, m obj) []any {
	text, called := textOf(m["content"]), asList(m["tool_calls"])
	if memory == nil || text == "" && len(called) == 0 {
		return nil
	}
	kept := memory.Kept(keyFor(text, called))
	if kept == nil {
		return nil
	}
	in, err := decode([]byte(`{"output":` + string(kept) + `}`))
	if err != nil {
		return nil
	}
	hadText, _, hadCalled := written(in["output"])
	had := asList(hadCalled)
	if bare(hadText) != bare(text) || len(had) != len(called) {
		return nil
	}
	for i, c := range called {
		is, was := asObj(c["function"]), asObj(had[i]["function"])
		if callID(c["id"]) != callID(had[i]["id"]) || str(is["name"]) != str(was["name"]) || !reflect.DeepEqual(input(str(is["arguments"])), input(str(was["arguments"]))) {
			return nil
		}
	}
	own, _ := in["output"].([]any)
	return own
}

func usageOf(u obj) obj {
	in, out := num(u["input_tokens"]), num(u["output_tokens"])
	return obj{"prompt_tokens": in, "completion_tokens": out, "total_tokens": in + out,
		"prompt_tokens_details":     obj{"cached_tokens": num(asObj(u["input_tokens_details"])["cached_tokens"])},
		"completion_tokens_details": obj{"reasoning_tokens": num(asObj(u["output_tokens_details"])["reasoning_tokens"])}}
}

// finishIn is why a response ended, in chat's words.
func finishIn(r obj, called bool) string {
	switch reason := str(asObj(r["incomplete_details"])["reason"]); {
	case reason == "content_filter":
		return "content_filter"
	case reason != "" || r["status"] == "incomplete":
		return "length"
	case called:
		return "tool_calls"
	}
	return "stop"
}

// FromResponse makes a whole response into a chat completion.
func FromResponse(body []byte, model string, memory Memory) ([]byte, error) {
	in, err := decode(body)
	if err != nil {
		return nil, err
	}
	if wrong := asObj(in["error"]); wrong != nil || in["status"] == "failed" {
		return nil, Failure(first(str(wrong["message"]), "The model failed, and its server didn't say why."))
	}
	text, thought, called := written(in["output"])
	remember(memory, in["output"])
	message := obj{"role": "assistant", "content": nil}
	if text != "" || len(called) == 0 {
		message["content"] = text
	}
	if thought != "" {
		message["reasoning_content"] = thought
	}
	if len(called) > 0 {
		message["tool_calls"] = called
	}
	return encode(obj{"id": chatID(in["id"]), "object": "chat.completion", "created": time.Now().Unix(), "model": model,
		"choices": []any{obj{"index": 0, "message": message, "logprobs": nil, "finish_reason": finishIn(in, len(called) > 0)}}, "usage": usageOf(asObj(in["usage"]))}), nil
}

// OnlyStream makes the events of the Responses API into a streamed chat completion, one event's data at a time.
type OnlyStream struct {
	chunks
	memory Memory
	calls  map[int]*sent // by their place in the answer
	last   string        // what is being written: text, or a thought
	place  [2]int        // and where in the answer
}

// sent is a call that the client knows of.
type sent struct {
	index int
	wrote bool // some of its arguments
}

func NewOnlyStream(model string, usage bool, memory Memory) *OnlyStream {
	return &OnlyStream{chunks: newChunks(model, usage), memory: memory, calls: map[int]*sent{}}
}

// write says a piece of text, with a gap when it begins another part of the answer.
func (s *OnlyStream) write(out *bytes.Buffer, as string, e obj, part any) {
	text, place := str(e["delta"]), [2]int{num(e["output_index"]), num(part)}
	if text == "" {
		return
	}
	if s.last == as && s.place != place {
		text = "\n\n" + text
	}
	s.last, s.place = as, place
	s.say(out, as, text)
}

func (s *OnlyStream) args(out *bytes.Buffer, at any, text string, whole bool) {
	c := s.calls[num(at)]
	if c == nil || text == "" || whole && c.wrote {
		return
	}
	c.wrote = true
	s.delta(out, obj{"tool_calls": []any{obj{"index": c.index, "function": obj{"arguments": text}}}}, nil)
}

// Data takes one event's data and returns the chunks it makes, if any.
func (s *OnlyStream) Data(data []byte) []byte {
	if s.ended {
		return nil
	}
	e, err := decode(data)
	if err != nil {
		return nil
	}
	var out bytes.Buffer
	switch e["type"] {
	case "response.created":
		s.start(&out, asObj(e["response"])["id"])
	case "response.output_item.added":
		s.start(&out, nil)
		if item := asObj(e["item"]); item["type"] == "function_call" {
			c := &sent{index: len(s.calls)}
			s.calls[num(e["output_index"])] = c
			s.delta(&out, obj{"tool_calls": []any{obj{"index": c.index, "id": orNew(str(item["call_id"])), "type": "function", "function": obj{"name": str(item["name"]), "arguments": ""}}}}, nil)
		}
	case "response.output_text.delta", "response.refusal.delta":
		s.start(&out, nil)
		s.write(&out, "content", e, e["content_index"])
	case "response.reasoning_summary_text.delta":
		s.start(&out, nil)
		s.write(&out, "reasoning_content", e, e["summary_index"])
	case "response.reasoning_text.delta":
		s.start(&out, nil)
		s.write(&out, "reasoning_content", e, e["content_index"])
	case "response.function_call_arguments.delta":
		s.args(&out, e["output_index"], str(e["delta"]), false)
	case "response.output_item.done": // some servers say a call's arguments only now
		if item := asObj(e["item"]); item["type"] == "function_call" {
			s.args(&out, e["output_index"], first(str(item["arguments"]), "{}"), true)
		}
	case "response.completed", "response.incomplete":
		r := asObj(e["response"])
		remember(s.memory, r["output"])
		s.start(&out, r["id"])
		s.finish(&out, finishIn(r, len(s.calls) > 0), usageOf(asObj(r["usage"])))
	case "response.failed":
		s.fail(&out, encode(obj{"error": first(str(asObj(asObj(e["response"])["error"])["message"]), "The model failed, and its server didn't say why.")}))
	case "error":
		s.fail(&out, data)
	}
	return out.Bytes()
}

// End is for a stream that is over without having said so.
func (s *OnlyStream) End() []byte {
	if s.ended {
		return nil
	}
	var out bytes.Buffer
	s.start(&out, nil)
	s.finish(&out, finishIn(nil, len(s.calls) > 0), usageOf(nil))
	return out.Bytes()
}

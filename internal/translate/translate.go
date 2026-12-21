// Package translate lets a tool that speaks Anthropic's Messages API (Claude Code) or OpenAI's Responses API (Codex) use a
// model served in OpenAI's chat API. What one API has and the other doesn't is left out, never guessed. A streamed answer is passed on as it comes;
// tool calls, whose arguments may arrive for several calls at once, are kept and passed on whole at the end.
//
// The rules here were first written and proven for Binders Hub, by the same author.
package translate

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

type obj = map[string]any

func asObj(v any) obj { o, _ := v.(obj); return o }

func asList(v any) []obj {
	switch v := v.(type) {
	case string:
		return []obj{{"type": "text", "text": v}}
	case []any:
		out := make([]obj, 0, len(v))
		for _, x := range v {
			if o, ok := x.(obj); ok {
				out = append(out, o)
			}
		}
		return out
	}
	return nil
}

func str(v any) string { s, _ := v.(string); return s }

func num(v any) int {
	switch n := v.(type) {
	case json.Number:
		f, _ := n.Float64()
		return int(f)
	case float64:
		return int(n)
	}
	return 0
}

// encode writes JSON as a client would have: no HTML escapes, no trailing newline.
func encode(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.Encode(v)
	return bytes.TrimRight(b.Bytes(), "\n")
}

func decode(data []byte) (obj, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber() // a number in a tool's arguments goes back exactly as it came
	var o obj
	err := d.Decode(&o)
	return o, err
}

func textOf(v any) string {
	var parts []string
	for _, b := range asList(v) {
		if t := str(b["text"]); b["type"] == "text" && t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n\n")
}

// Request makes an Anthropic request into a chat completion request for model.
func Request(body []byte, model string) ([]byte, error) {
	in, err := decode(body)
	if err != nil {
		return nil, err
	}
	messages, tools := []any{}, []any{}
	named := map[string]bool{}
	addTool := func(t obj) {
		schema, name := asObj(t["input_schema"]), str(t["name"])
		if schema == nil || named[name] {
			return // a server-side tool, which only Anthropic can run
		}
		named[name] = true
		fn := obj{"name": name, "parameters": schema}
		if d := str(t["description"]); d != "" {
			fn["description"] = d
		}
		tools = append(tools, obj{"type": "function", "function": fn})
	}
	for _, t := range asList(in["tools"]) {
		addTool(t)
	}
	if system := textOf(in["system"]); system != "" {
		messages = append(messages, obj{"role": "system", "content": system})
	}
	for _, m := range asList(in["messages"]) {
		blocks := asList(m["content"])
		switch str(m["role"]) {
		case "system": // said in the middle of a conversation, where tools may be given too
			if text := textOf(m["content"]); text != "" {
				messages = append(messages, obj{"role": "system", "content": text})
			}
			for _, b := range blocks {
				if b["type"] == "tool_addition" {
					addTool(asObj(asObj(b["tool"])["definition"]))
				}
			}
		case "assistant":
			var text, thought strings.Builder
			calls := []any{}
			for _, b := range blocks {
				switch b["type"] {
				case "text":
					text.WriteString(str(b["text"]))
				case "thinking":
					thought.WriteString(str(b["thinking"]))
				case "tool_use":
					input := b["input"]
					if input == nil {
						input = obj{}
					}
					calls = append(calls, obj{"id": str(b["id"]), "type": "function", "function": obj{"name": str(b["name"]), "arguments": string(encode(input))}})
				}
			}
			out := obj{"role": "assistant", "content": nil}
			if text.Len() > 0 {
				out["content"] = text.String()
			}
			if len(calls) > 0 {
				out["tool_calls"] = calls
			}
			if thought.Len() > 0 {
				out["reasoning_content"] = thought.String()
			}
			messages = append(messages, out)
		default:
			// Each tool result is a message of its own, right after the call it answers; what the person said comes after.
			parts, plain := []any{}, true
			for _, b := range blocks {
				if b["type"] == "tool_result" {
					messages = append(messages, obj{"role": "tool", "tool_call_id": str(b["tool_use_id"]), "content": result(b)})
				} else if p := part(b); p != nil {
					plain = plain && p["type"] == "text"
					parts = append(parts, p)
				}
			}
			if len(parts) == 0 {
				continue
			}
			var content any = parts
			if plain {
				texts := make([]string, len(parts))
				for i, p := range parts {
					texts[i] = str(p.(obj)["text"])
				}
				content = strings.Join(texts, "\n\n")
			}
			messages = append(messages, obj{"role": "user", "content": content})
		}
	}
	out := obj{"model": model, "messages": messages}
	if in["stream"] == true {
		out["stream"], out["stream_options"] = true, obj{"include_usage": true}
	}
	for from, to := range map[string]string{"max_tokens": "max_tokens", "temperature": "temperature", "top_p": "top_p", "top_k": "top_k"} {
		if v, ok := in[from]; ok && v != nil {
			out[to] = v
		}
	}
	if stops, ok := in["stop_sequences"].([]any); ok && len(stops) > 0 {
		out["stop"] = stops[:min(4, len(stops))]
	}
	if effort := str(asObj(in["output_config"])["effort"]); effort != "" {
		out["reasoning_effort"] = effort
	}
	if len(tools) > 0 {
		out["tools"] = tools
		choice := asObj(in["tool_choice"])
		switch choice["type"] {
		case "any":
			out["tool_choice"] = "required"
		case "none":
			out["tool_choice"] = "none"
		case "tool":
			out["tool_choice"] = obj{"type": "function", "function": obj{"name": choice["name"]}}
		case "auto":
			out["tool_choice"] = "auto"
		}
		if choice["disable_parallel_tool_use"] == true {
			out["parallel_tool_calls"] = false
		}
	}
	return encode(out), nil
}

func result(b obj) string {
	var parts []string
	for _, p := range asList(b["content"]) {
		switch p["type"] {
		case "text":
			if t := str(p["text"]); t != "" {
				parts = append(parts, t)
			}
		case "image":
			parts = append(parts, "[a picture]") // a tool message holds text alone
		}
	}
	text := strings.Join(parts, "\n")
	if b["is_error"] == true {
		return "Error: " + text
	}
	return text
}

func part(b obj) obj {
	source := asObj(b["source"])
	switch b["type"] {
	case "text":
		if t := str(b["text"]); t != "" {
			return obj{"type": "text", "text": t}
		}
	case "image":
		if source["type"] == "base64" {
			return obj{"type": "image_url", "image_url": obj{"url": "data:" + str(source["media_type"]) + ";base64," + str(source["data"])}}
		}
		if source["type"] == "url" {
			return obj{"type": "image_url", "image_url": obj{"url": source["url"]}}
		}
	case "document":
		if source["type"] == "text" {
			return obj{"type": "text", "text": "[a document: " + str(source["data"]) + "]"}
		}
		return obj{"type": "text", "text": "[a document]"}
	}
	return nil
}

var stops = map[string]string{"stop": "end_turn", "length": "max_tokens", "tool_calls": "tool_use", "function_call": "tool_use", "content_filter": "refusal"}

func usage(v any) obj {
	u := asObj(v)
	cached := num(asObj(u["prompt_tokens_details"])["cached_tokens"])
	return obj{"input_tokens": max(0, num(u["prompt_tokens"])-cached), "output_tokens": num(u["completion_tokens"]), "cache_read_input_tokens": cached, "cache_creation_input_tokens": 0}
}

func thoughtOf(o obj) string {
	if t := str(o["reasoning_content"]); t != "" {
		return t
	}
	return str(o["reasoning"])
}

func input(arguments string) any {
	if o, err := decode([]byte(arguments)); err == nil && o != nil {
		return o
	}
	return obj{}
}

func newID(prefix string) string {
	b := make([]byte, 12)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

var notID = regexp.MustCompile(`[^\w-]`)

func messageID(id any) string {
	if s := notID.ReplaceAllString(str(id), ""); s != "" {
		return "msg_" + s
	}
	return newID("msg_")
}

// Answer makes a whole chat completion into an Anthropic message.
func Answer(body []byte, model string) ([]byte, error) {
	in, err := decode(body)
	if err != nil {
		return nil, err
	}
	var choice obj
	if choices := asList(in["choices"]); len(choices) > 0 {
		choice = choices[0]
	}
	message := asObj(choice["message"])
	content := []any{}
	if t := thoughtOf(message); t != "" {
		content = append(content, obj{"type": "thinking", "thinking": t, "signature": ""})
	}
	if t := str(message["content"]); t != "" {
		content = append(content, obj{"type": "text", "text": t})
	}
	calls := asList(message["tool_calls"])
	for _, c := range calls {
		fn := asObj(c["function"])
		content = append(content, obj{"type": "tool_use", "id": orNew(str(c["id"])), "name": str(fn["name"]), "input": input(str(fn["arguments"]))})
	}
	return encode(obj{"id": messageID(in["id"]), "type": "message", "role": "assistant", "model": model, "content": content,
		"stop_reason": stopOf(str(choice["finish_reason"]), len(calls) > 0), "stop_sequence": nil, "usage": usage(in["usage"])}), nil
}

func orNew(id string) string {
	if id == "" {
		return newID("toolu_")
	}
	return id
}

func stopOf(finish string, called bool) string {
	if called && finish != "length" {
		return "tool_use"
	}
	if s := stops[finish]; s != "" {
		return s
	}
	return "end_turn"
}

// Stream makes a streamed chat completion into Anthropic's events, one line of data at a time.
type Stream struct {
	model   string
	started bool
	ended   bool
	index   int
	open    string
	finish  string
	usage   any
	calls   map[int]*call
}

type call struct {
	id, name string
	args     strings.Builder
}

func NewStream(model string) *Stream { return &Stream{model: model, index: -1, calls: map[int]*call{}} }

func event(out *bytes.Buffer, kind string, data obj) {
	data["type"] = kind
	out.WriteString("event: " + kind + "\ndata: ")
	out.Write(encode(data))
	out.WriteString("\n\n")
}

func (s *Stream) start(out *bytes.Buffer, id any) {
	if s.started {
		return
	}
	s.started = true
	event(out, "message_start", obj{"message": obj{"id": messageID(id), "type": "message", "role": "assistant", "model": s.model, "content": []any{}, "stop_reason": nil, "stop_sequence": nil,
		"usage": obj{"input_tokens": 0, "output_tokens": 0, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0}}})
}

func (s *Stream) close(out *bytes.Buffer) {
	if s.open == "" {
		return
	}
	if s.open == "thinking" {
		event(out, "content_block_delta", obj{"index": s.index, "delta": obj{"type": "signature_delta", "signature": ""}})
	}
	event(out, "content_block_stop", obj{"index": s.index})
	s.open = ""
}

func (s *Stream) into(out *bytes.Buffer, kind string) {
	if s.open == kind {
		return
	}
	s.close(out)
	s.index++
	s.open = kind
	block := obj{"type": "text", "text": ""}
	if kind == "thinking" {
		block = obj{"type": "thinking", "thinking": "", "signature": ""}
	}
	event(out, "content_block_start", obj{"index": s.index, "content_block": block})
}

// keep gathers the pieces of tool calls, which may come for several calls at once.
func keep(calls map[int]*call, delta obj) {
	for _, c := range asList(delta["tool_calls"]) {
		at := num(c["index"])
		kept := calls[at]
		if kept == nil {
			kept = &call{}
			calls[at] = kept
		}
		fn := asObj(c["function"])
		kept.id, kept.name = first(str(c["id"]), kept.id), first(str(fn["name"]), kept.name)
		kept.args.WriteString(str(fn["arguments"]))
	}
}

// Data takes one event's data and returns the events it makes, if any.
func (s *Stream) Data(data []byte) []byte {
	if s.ended {
		return nil
	}
	if string(data) == "[DONE]" {
		return s.End()
	}
	chunk, err := decode(data)
	if err != nil {
		return nil
	}
	var out bytes.Buffer
	s.start(&out, chunk["id"])
	if e, failed := chunk["error"]; failed && e != nil {
		s.close(&out)
		s.ended = true
		message := first(str(asObj(e)["message"]), str(e), "The model stopped.")
		event(&out, "error", obj{"error": obj{"type": "api_error", "message": message}})
		return out.Bytes()
	}
	if u := asObj(chunk["usage"]); u != nil {
		s.usage = u
	}
	choices := asList(chunk["choices"])
	if len(choices) == 0 {
		return out.Bytes()
	}
	delta := asObj(choices[0]["delta"])
	if t := thoughtOf(delta); t != "" {
		s.into(&out, "thinking")
		event(&out, "content_block_delta", obj{"index": s.index, "delta": obj{"type": "thinking_delta", "thinking": t}})
	}
	if t := str(delta["content"]); t != "" {
		s.into(&out, "text")
		event(&out, "content_block_delta", obj{"index": s.index, "delta": obj{"type": "text_delta", "text": t}})
	}
	keep(s.calls, delta)
	if f := str(choices[0]["finish_reason"]); f != "" {
		s.finish = f
	}
	return out.Bytes()
}

// End says the rest once the answer is over: its tool calls, why it stopped and what it used.
func (s *Stream) End() []byte {
	if s.ended {
		return nil
	}
	s.ended = true
	var out bytes.Buffer
	s.start(&out, nil)
	s.close(&out)
	order := make([]int, 0, len(s.calls))
	for at := range s.calls {
		order = append(order, at)
	}
	sort.Ints(order)
	for _, at := range order {
		c := s.calls[at]
		s.index++
		event(&out, "content_block_start", obj{"index": s.index, "content_block": obj{"type": "tool_use", "id": orNew(c.id), "name": c.name, "input": obj{}}})
		event(&out, "content_block_delta", obj{"index": s.index, "delta": obj{"type": "input_json_delta", "partial_json": string(encode(input(c.args.String())))}})
		event(&out, "content_block_stop", obj{"index": s.index})
	}
	event(&out, "message_delta", obj{"delta": obj{"stop_reason": stopOf(s.finish, len(s.calls) > 0), "stop_sequence": nil}, "usage": usage(s.usage)})
	event(&out, "message_stop", obj{})
	return out.Bytes()
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

var tooLong = regexp.MustCompile(`(?i)context.?length|context window|maximum context|too many tokens|prompt is too long|input is too long|reduce the length`)

// Error says a server's error in the client's API, in the words that start the client's own recovery: Claude Code
// shortens a conversation when it reads "prompt is too long".
func Error(api string, status int, body []byte) []byte {
	in, _ := decode(body)
	message := first(str(asObj(in["error"])["message"]), str(in["error"]), str(in["message"]), strings.TrimSpace(string(body[:min(500, len(body))])), "The model refused the request.")
	code := str(asObj(in["error"])["code"])
	long := code == "context_length_exceeded" || tooLong.MatchString(message)
	if api == "messages" {
		kind := "invalid_request_error"
		switch {
		case long:
			if !strings.Contains(strings.ToLower(message), "prompt is too long") {
				message = "prompt is too long: " + message
			}
		case status == 401:
			kind = "authentication_error"
		case status == 403:
			kind = "permission_error"
		case status == 404:
			kind = "not_found_error"
		case status == 413:
			kind = "request_too_large"
		case status == 429:
			kind = "rate_limit_error"
		case status == 503 || status == 529:
			kind = "overloaded_error"
		case status >= 500:
			kind = "api_error"
		}
		return encode(obj{"type": "error", "error": obj{"type": kind, "message": message}})
	}
	kind := "invalid_request_error"
	if status == 429 {
		kind = "rate_limit_exceeded"
	} else if status >= 500 {
		kind = "server_error"
	}
	e := obj{"message": message, "type": kind}
	if long {
		e["code"] = "context_length_exceeded"
	} else if code != "" {
		e["code"] = code
	}
	return encode(obj{"error": e})
}

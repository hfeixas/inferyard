package translate

import (
	"bytes"
	"errors"
	"sort"
	"strings"
	"time"
)

// OpenAI's Responses API, which Codex speaks, for a model served in the chat API.

// Tools remembers how a Responses request named its tools, since the chat API knows only plain functions: a tool in a
// namespace gets a joined name, and a tool that takes free text takes it as its one argument.
type Tools map[string]toolName

type toolName struct {
	namespace, name string
	free            bool
}

func (t Tools) of(name string) toolName {
	if n, ok := t[name]; ok {
		return n
	}
	return toolName{name: name}
}

func joined(namespace, name string) string {
	if namespace == "" {
		return name
	}
	return namespace + "__" + name
}

// ErrKept is for a request that counts on the server having kept the conversation, which a chat server doesn't.
var ErrKept = errors.New("this model's server keeps no conversations: send the whole input instead of previous_response_id")

// FromResponses makes a Responses request into a chat completion request for model.
func FromResponses(body []byte, model string) ([]byte, Tools, error) {
	in, err := decode(body)
	if err != nil {
		return nil, nil, err
	}
	if str(in["previous_response_id"]) != "" {
		return nil, nil, ErrKept
	}
	known, tools := Tools{}, []any{}
	var add func(t obj, namespace string)
	add = func(t obj, namespace string) {
		name := joined(namespace, str(t["name"]))
		if _, twice := known[name]; twice {
			return
		}
		fn := obj{"name": name}
		if d := str(t["description"]); d != "" {
			fn["description"] = d
		}
		switch t["type"] {
		case "function":
			known[name] = toolName{namespace, str(t["name"]), false}
			fn["parameters"] = t["parameters"]
			if asObj(t["parameters"]) == nil {
				fn["parameters"] = obj{"type": "object", "properties": obj{}}
			}
		case "custom":
			known[name] = toolName{namespace, str(t["name"]), true}
			about := "The tool's whole input, as plain text."
			if d := str(asObj(t["format"])["definition"]); d != "" {
				about += " It must follow this grammar:\n" + d
			}
			fn["parameters"] = obj{"type": "object", "properties": obj{"input": obj{"type": "string", "description": about}}, "required": []any{"input"}}
		case "namespace":
			for _, inner := range asList(t["tools"]) {
				add(inner, str(t["name"]))
			}
			return
		default:
			return // a tool only OpenAI can run
		}
		tools = append(tools, obj{"type": "function", "function": fn})
	}
	for _, t := range asList(in["tools"]) {
		add(t, "")
	}

	messages := []any{}
	var opening []string // many models take one system message, and only first
	if s := str(in["instructions"]); s != "" {
		opening = append(opening, s)
	}
	var said obj // the assistant's turn so far: Responses keeps its thoughts, words and calls apart
	begin := func() {
		if len(opening) > 0 {
			messages = append(messages, obj{"role": "system", "content": strings.Join(opening, "\n\n")})
			opening = nil
		}
	}
	turn := func() obj {
		begin()
		if said == nil {
			said = obj{"role": "assistant", "content": nil}
			messages = append(messages, said)
		}
		return said
	}
	join := func(o obj, key, text string) {
		if text == "" {
			return
		}
		if had := str(o[key]); had != "" {
			text = had + "\n\n" + text
		}
		o[key] = text
	}
	called := func(item obj, arguments string) {
		t := turn()
		list, _ := t["tool_calls"].([]any)
		t["tool_calls"] = append(list, obj{"id": str(item["call_id"]), "type": "function", "function": obj{"name": joined(str(item["namespace"]), str(item["name"])), "arguments": arguments}})
	}
	items := asList(in["input"])
	if text, plain := in["input"].(string); plain {
		items = []obj{{"role": "user", "content": text}}
	}
	for _, item := range items {
		switch kind := first(str(item["type"]), "message"); kind {
		case "message":
			switch role := str(item["role"]); role {
			case "assistant":
				if text := inputText(item["content"]); text != "" {
					join(turn(), "content", text)
				}
			case "system", "developer":
				text := inputText(item["content"])
				if text == "" {
					continue
				}
				if len(messages) == 0 {
					opening = append(opening, text)
					continue
				}
				said = nil
				messages = append(messages, obj{"role": "system", "content": text})
			default:
				begin()
				said = nil
				if content := inputParts(item["content"]); content != nil {
					messages = append(messages, obj{"role": "user", "content": content})
				}
			}
		case "reasoning":
			var parts []string
			for _, key := range []string{"content", "summary"} {
				for _, p := range asList(item[key]) {
					if t := str(p["text"]); t != "" {
						parts = append(parts, t)
					}
				}
				if len(parts) > 0 {
					break // the summary says the same again
				}
			}
			if len(parts) > 0 {
				if said != nil && (said["content"] != nil || said["tool_calls"] != nil) {
					said = nil // it thought again, so this is another turn
				}
				join(turn(), "reasoning_content", strings.Join(parts, "\n\n"))
			}
		case "function_call":
			called(item, first(str(item["arguments"]), "{}"))
		case "custom_tool_call":
			called(item, string(encode(obj{"input": str(item["input"])})))
		case "function_call_output", "custom_tool_call_output":
			begin()
			said = nil
			messages = append(messages, obj{"role": "tool", "tool_call_id": str(item["call_id"]), "content": inputText(item["output"])})
		}
	}
	begin()

	out := obj{"model": model, "messages": messages}
	if in["stream"] == true {
		out["stream"], out["stream_options"] = true, obj{"include_usage": true}
	}
	for from, to := range map[string]string{"max_output_tokens": "max_tokens", "temperature": "temperature", "top_p": "top_p"} {
		if v := in[from]; v != nil {
			out[to] = v
		}
	}
	if effort := str(asObj(in["reasoning"])["effort"]); effort != "" {
		out["reasoning_effort"] = effort
	}
	switch format := asObj(asObj(in["text"])["format"]); format["type"] {
	case "json_object":
		out["response_format"] = obj{"type": "json_object"}
	case "json_schema":
		schema := obj{"name": first(str(format["name"]), "answer"), "schema": format["schema"]}
		if format["strict"] != nil {
			schema["strict"] = format["strict"]
		}
		out["response_format"] = obj{"type": "json_schema", "json_schema": schema}
	}
	if len(tools) > 0 {
		out["tools"] = tools
		if v, ok := in["parallel_tool_calls"].(bool); ok {
			out["parallel_tool_calls"] = v
		}
		switch choice := in["tool_choice"].(type) {
		case string:
			out["tool_choice"] = choice
		case obj:
			if name := str(choice["name"]); name != "" {
				out["tool_choice"] = obj{"type": "function", "function": obj{"name": joined(str(choice["namespace"]), name)}}
			}
		}
	}
	return encode(out), known, nil
}

func inputText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	var parts []string
	for _, p := range asList(v) {
		switch p["type"] {
		case "input_text", "output_text", "text", "refusal":
			if t := first(str(p["text"]), str(p["refusal"])); t != "" {
				parts = append(parts, t)
			}
		case "input_image":
			parts = append(parts, "[a picture]")
		case "input_file":
			parts = append(parts, "[a file]")
		}
	}
	return strings.Join(parts, "\n\n")
}

// inputParts is what a person said: plain text when that is all, and parts when there are pictures.
func inputParts(v any) any {
	parts, pictures := []any{}, false
	for _, p := range asList(v) {
		if url := str(p["image_url"]); p["type"] == "input_image" && url != "" {
			pictures = true
			parts = append(parts, obj{"type": "image_url", "image_url": obj{"url": url}})
		} else if t := inputText([]any{p}); t != "" {
			parts = append(parts, obj{"type": "text", "text": t})
		}
	}
	if pictures {
		return parts
	}
	if text := inputText(v); text != "" {
		return text
	}
	return nil
}

func responseUsage(v any) obj {
	u := asObj(v)
	in, out := num(u["prompt_tokens"]), num(u["completion_tokens"])
	return obj{"input_tokens": in, "input_tokens_details": obj{"cached_tokens": num(asObj(u["prompt_tokens_details"])["cached_tokens"])},
		"output_tokens": out, "output_tokens_details": obj{"reasoning_tokens": num(asObj(u["completion_tokens_details"])["reasoning_tokens"])}, "total_tokens": in + out}
}

func (t Tools) item(c *call, status string) obj {
	n := t.of(c.name)
	o := obj{"id": newID("fc_"), "type": "function_call", "status": status, "call_id": first(c.id, newID("call_")), "name": n.name}
	if n.namespace != "" {
		o["namespace"] = n.namespace
	}
	args := strings.TrimSpace(c.args.String())
	if n.free {
		o["id"], o["type"] = newID("ctc_"), "custom_tool_call"
		if given, err := decode([]byte(args)); err == nil && given["input"] != nil {
			args = str(given["input"])
		}
		o["input"] = args
	} else {
		o["arguments"] = first(args, "{}")
	}
	return o
}

func thoughtItem(id, text string) obj {
	return obj{"id": id, "type": "reasoning", "summary": []any{}, "content": []any{obj{"type": "reasoning_text", "text": text}}}
}

func textItem(id, text, status string) obj {
	return obj{"id": id, "type": "message", "status": status, "role": "assistant", "content": []any{obj{"type": "output_text", "text": text, "annotations": []any{}}}}
}

func response(id, model, status string, at int64, output []any, usage any) obj {
	return obj{"id": id, "object": "response", "created_at": at, "status": status, "model": model, "output": output, "usage": usage, "error": nil, "incomplete_details": nil}
}

// ending is how a finished response is reported, from why the model stopped.
func ending(finish string, r obj) (event string) {
	switch finish {
	case "length":
		r["status"], r["incomplete_details"] = "incomplete", obj{"reason": "max_output_tokens"}
	case "content_filter":
		r["status"], r["incomplete_details"] = "incomplete", obj{"reason": "content_filter"}
	default:
		return "response.completed"
	}
	return "response.incomplete"
}

// ToResponse makes a whole chat completion into a response.
func ToResponse(body []byte, model string, tools Tools) ([]byte, error) {
	in, err := decode(body)
	if err != nil {
		return nil, err
	}
	var choice obj
	if choices := asList(in["choices"]); len(choices) > 0 {
		choice = choices[0]
	}
	message, output := asObj(choice["message"]), []any{}
	if t := thoughtOf(message); t != "" {
		output = append(output, thoughtItem(newID("rs_"), t))
	}
	if t := str(message["content"]); t != "" {
		output = append(output, textItem(newID("msg_"), t, "completed"))
	}
	for _, c := range asList(message["tool_calls"]) {
		fn := asObj(c["function"])
		one := &call{id: str(c["id"]), name: str(fn["name"])}
		one.args.WriteString(str(fn["arguments"]))
		output = append(output, tools.item(one, "completed"))
	}
	r := response(newID("resp_"), model, "completed", time.Now().Unix(), output, responseUsage(in["usage"]))
	ending(str(choice["finish_reason"]), r)
	return encode(r), nil
}

// ResponseStream makes a streamed chat completion into the Responses API's events.
type ResponseStream struct {
	id, model string
	at        int64
	tools     Tools
	number    int
	started   bool
	ended     bool
	open      string // the item being written: "", reasoning or message
	itemID    string
	text      strings.Builder
	output    []any
	finish    string
	usage     any
	calls     map[int]*call
}

func NewResponseStream(model string, tools Tools) *ResponseStream {
	return &ResponseStream{id: newID("resp_"), model: model, at: time.Now().Unix(), tools: tools, output: []any{}, calls: map[int]*call{}}
}

func (s *ResponseStream) say(out *bytes.Buffer, kind string, data obj) {
	data["sequence_number"] = s.number
	s.number++
	event(out, kind, data)
}

func (s *ResponseStream) start(out *bytes.Buffer) {
	if s.started {
		return
	}
	s.started = true
	for _, kind := range []string{"response.created", "response.in_progress"} {
		s.say(out, kind, obj{"response": response(s.id, s.model, "in_progress", s.at, []any{}, nil)})
	}
}

func (s *ResponseStream) into(out *bytes.Buffer, kind string) {
	if s.open == kind {
		return
	}
	s.close(out)
	s.open = kind
	s.text.Reset()
	item, part := obj{}, obj{}
	if kind == "reasoning" {
		s.itemID = newID("rs_")
		item, part = obj{"id": s.itemID, "type": "reasoning", "summary": []any{}, "content": []any{}}, obj{"type": "reasoning_text", "text": ""}
	} else {
		s.itemID = newID("msg_")
		item, part = obj{"id": s.itemID, "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}}, obj{"type": "output_text", "text": "", "annotations": []any{}}
	}
	s.say(out, "response.output_item.added", obj{"output_index": len(s.output), "item": item})
	s.say(out, "response.content_part.added", obj{"item_id": s.itemID, "output_index": len(s.output), "content_index": 0, "part": part})
}

func (s *ResponseStream) write(out *bytes.Buffer, kind, text string) {
	s.into(out, kind)
	s.text.WriteString(text)
	name := "response.output_text.delta"
	if kind == "reasoning" {
		name = "response.reasoning_text.delta"
	}
	s.say(out, name, obj{"item_id": s.itemID, "output_index": len(s.output), "content_index": 0, "delta": text})
}

func (s *ResponseStream) close(out *bytes.Buffer) {
	if s.open == "" {
		return
	}
	text := s.text.String()
	item, name := textItem(s.itemID, text, "completed"), "response.output_text.done"
	if s.open == "reasoning" {
		item, name = thoughtItem(s.itemID, text), "response.reasoning_text.done"
	}
	at := obj{"item_id": s.itemID, "output_index": len(s.output), "content_index": 0}
	with := func(key string, v any) obj {
		o := obj{key: v}
		for k, x := range at {
			o[k] = x
		}
		return o
	}
	s.say(out, name, with("text", text))
	s.say(out, "response.content_part.done", with("part", item["content"].([]any)[0]))
	s.say(out, "response.output_item.done", obj{"output_index": len(s.output), "item": item})
	s.output = append(s.output, item)
	s.open = ""
}

// Data takes one event's data and returns the events it makes, if any.
func (s *ResponseStream) Data(data []byte) []byte {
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
	s.start(&out)
	if e, failed := chunk["error"]; failed && e != nil {
		s.ended = true
		r := response(s.id, s.model, "failed", s.at, s.output, nil)
		r["error"] = obj{"code": "server_error", "message": first(str(asObj(e)["message"]), str(e), "The model stopped.")}
		s.say(&out, "response.failed", obj{"response": r})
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
		s.write(&out, "reasoning", t)
	}
	if t := str(delta["content"]); t != "" {
		s.write(&out, "message", t)
	}
	keep(s.calls, delta)
	if f := str(choices[0]["finish_reason"]); f != "" {
		s.finish = f
	}
	return out.Bytes()
}

// End says the rest once the answer is over: its tool calls, and the whole response.
func (s *ResponseStream) End() []byte {
	if s.ended {
		return nil
	}
	s.ended = true
	var out bytes.Buffer
	s.start(&out)
	s.close(&out)
	order := make([]int, 0, len(s.calls))
	for at := range s.calls {
		order = append(order, at)
	}
	sort.Ints(order)
	for _, at := range order {
		item := s.tools.item(s.calls[at], "completed")
		field, name := "arguments", "response.function_call_arguments"
		if item["type"] == "custom_tool_call" {
			field, name = "input", "response.custom_tool_call_input"
		}
		begun := obj{}
		for k, v := range item {
			begun[k] = v
		}
		begun["status"], begun[field] = "in_progress", ""
		s.say(&out, "response.output_item.added", obj{"output_index": len(s.output), "item": begun})
		s.say(&out, name+".delta", obj{"item_id": item["id"], "output_index": len(s.output), "delta": item[field]})
		s.say(&out, name+".done", obj{"item_id": item["id"], "output_index": len(s.output), field: item[field]})
		s.say(&out, "response.output_item.done", obj{"output_index": len(s.output), "item": item})
		s.output = append(s.output, item)
	}
	r := response(s.id, s.model, "completed", s.at, s.output, responseUsage(s.usage))
	s.say(&out, ending(s.finish, r), obj{"response": r})
	return out.Bytes()
}

// ResponseFailed is the event that ends a response which can't go on.
func ResponseFailed(message string) []byte {
	var out bytes.Buffer
	r := response(newID("resp_"), "", "failed", time.Now().Unix(), []any{}, nil)
	r["error"] = obj{"code": "server_error", "message": message}
	event(&out, "response.failed", obj{"response": r})
	return out.Bytes()
}

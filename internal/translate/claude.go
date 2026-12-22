package translate

import (
	"bytes"
	"errors"
	"strings"
	"time"
)

// The other way round: a tool that speaks OpenAI's chat API, for a model whose server speaks only Claude's.

// ErrOne is for a request that wants several answers at once, which Claude's API can't give.
var ErrOne = errors.New("this model's server gives one answer to a request: leave out n, and ask again for another")

// most is how long an answer may get when the request doesn't say. Claude's API must be told, and every Claude model
// that is still served can write this much.
const most = 64000

// ToMessages makes a chat completion request into one for Claude's Messages API. It also says whether the client asked
// for the usage of a streamed answer. A context of 0 is one that isn't known.
func ToMessages(body []byte, model string, context int) (request []byte, wantsUsage bool, err error) {
	in, err := decode(body)
	if err != nil {
		return nil, false, err
	}
	if num(in["n"]) > 1 {
		return nil, false, ErrOne
	}
	var system, messages []any
	add := func(role string, blocks []any) { // two turns of one side are one turn, so that a call's results stay together
		if len(blocks) == 0 {
			return
		}
		if n := len(messages); n > 0 {
			if last := messages[n-1].(obj); last["role"] == role {
				last["content"] = append(last["content"].([]any), blocks...)
				return
			}
		}
		messages = append(messages, obj{"role": role, "content": blocks})
	}
	answered := false
	for _, m := range asList(in["messages"]) {
		switch str(m["role"]) {
		case "system", "developer": // Anthropic's own chat API puts them all first too
			if text := textOf(m["content"]); text != "" {
				system = append(system, obj{"type": "text", "text": text})
			}
		case "assistant":
			answered = true
			// What it thought is left out: Claude's API takes thoughts back only with its signature, which chat has no place for.
			blocks := blocksOf(m["content"])
			for _, c := range asList(m["tool_calls"]) {
				fn := asObj(c["function"])
				blocks = append(blocks, obj{"type": "tool_use", "id": claudeID(c["id"]), "name": str(fn["name"]), "input": input(str(fn["arguments"]))})
			}
			add("assistant", blocks)
		case "tool":
			b := obj{"type": "tool_result", "tool_use_id": claudeID(m["tool_call_id"])}
			if said := blocksOf(m["content"]); len(said) > 0 {
				b["content"] = said
			}
			add("user", []any{b})
		default:
			add("user", blocksOf(m["content"]))
		}
	}
	out := obj{"model": model, "messages": messages, "max_tokens": most}
	if context > 0 {
		out["max_tokens"] = min(most, max(1, context/2))
	}
	for _, name := range []string{"max_tokens", "max_completion_tokens"} {
		if n := num(in[name]); n > 0 {
			out["max_tokens"] = n
		}
	}
	if in["stream"] == true {
		out["stream"] = true
		wantsUsage = asObj(in["stream_options"])["include_usage"] == true
	}
	// Claude's newer models refuse a request that sets these to anything but their defaults, and many tools always set them.
	if !strings.Contains(strings.ToLower(model), "claude") {
		for _, name := range []string{"temperature", "top_p", "top_k"} {
			if v := in[name]; v != nil {
				out[name] = v
			}
		}
	}
	var stops []any
	if one := str(in["stop"]); one != "" {
		stops = append(stops, one)
	}
	if several, ok := in["stop"].([]any); ok {
		stops = several
	}
	kept := []any{}
	for _, s := range stops {
		if strings.TrimSpace(str(s)) != "" { // it refuses one that is only spaces
			kept = append(kept, s)
		}
	}
	if len(kept) > 0 {
		out["stop_sequences"] = kept
	}
	config := obj{}
	switch effort := str(in["reasoning_effort"]); effort {
	case "":
	case "none", "minimal":
		config["effort"] = "low"
	default:
		config["effort"] = effort
	}
	if f := asObj(in["response_format"]); f["type"] == "json_schema" {
		if schema := asObj(asObj(f["json_schema"])["schema"]); schema != nil {
			config["format"] = obj{"type": "json_schema", "schema": schema}
		}
	}
	if len(config) > 0 {
		out["output_config"] = config
	}
	tools := []any{}
	for _, t := range asList(in["tools"]) {
		fn := asObj(t["function"])
		if t["type"] != "function" || fn == nil {
			continue
		}
		schema := asObj(fn["parameters"])
		if schema == nil {
			schema = obj{"type": "object", "properties": obj{}}
		}
		tool := obj{"name": str(fn["name"]), "input_schema": schema}
		if d := str(fn["description"]); d != "" {
			tool["description"] = d
		}
		tools = append(tools, tool)
	}
	if len(tools) > 0 {
		out["tools"] = tools
		choice := obj{"type": "auto"}
		switch c := in["tool_choice"].(type) {
		case string:
			choice["type"] = map[string]string{"required": "any", "none": "none"}[c]
			if choice["type"] == "" {
				choice["type"] = "auto"
			}
		case obj:
			if name := str(asObj(c["function"])["name"]); name != "" {
				choice = obj{"type": "tool", "name": name}
			}
		}
		if in["parallel_tool_calls"] == false && choice["type"] != "none" {
			choice["disable_parallel_tool_use"] = true
		}
		if len(choice) > 1 || choice["type"] != "auto" {
			out["tool_choice"] = choice
		}
	}
	// OpenAI's servers keep a prompt by themselves. Claude's keep what they are told to, and without this a long
	// conversation is read, and paid for, from its start at every turn. Keeping costs a little, so one question alone isn't.
	if len(tools) > 0 || answered {
		keepTo(system)
		if n := len(messages); n > 0 {
			keepTo(messages[n-1].(obj)["content"].([]any))
		}
	}
	if len(system) > 0 {
		out["system"] = system
	}
	return encode(out), wantsUsage, nil
}

// keepTo asks for the prompt to be kept up to the end of these blocks.
func keepTo(blocks []any) {
	if n := len(blocks); n > 0 {
		blocks[n-1].(obj)["cache_control"] = obj{"type": "ephemeral"}
	}
}

// blocksOf is a chat message's content in Claude's form. It refuses empty text, so that goes.
func blocksOf(content any) []any {
	out := []any{}
	for _, p := range asList(content) {
		switch p["type"] {
		case "text":
			if t := str(p["text"]); t != "" {
				out = append(out, obj{"type": "text", "text": t})
			}
		case "image_url":
			url := str(asObj(p["image_url"])["url"])
			if url == "" {
				url = str(p["image_url"])
			}
			if source := sourceOf(url); source != nil {
				out = append(out, obj{"type": "image", "source": source})
			}
		case "file":
			f := asObj(p["file"])
			source := sourceOf(str(f["file_data"]))
			if source == nil || source["media_type"] != "application/pdf" {
				out = append(out, obj{"type": "text", "text": "[a file: " + first(str(f["filename"]), "no name") + "]"})
				continue
			}
			b := obj{"type": "document", "source": source}
			if name := str(f["filename"]); name != "" {
				b["title"] = name
			}
			out = append(out, b)
		case "input_audio":
			out = append(out, obj{"type": "text", "text": "[a recording]"})
		}
	}
	return out
}

func sourceOf(url string) obj {
	if data, is := strings.CutPrefix(url, "data:"); is {
		about, data, _ := strings.Cut(data, ",")
		kind, coded := strings.CutSuffix(about, ";base64")
		if !coded || data == "" {
			return nil
		}
		kind, _, _ = strings.Cut(kind, ";")
		return obj{"type": "base64", "media_type": kind, "data": data}
	}
	if strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "http://") {
		return obj{"type": "url", "url": url}
	}
	return nil
}

// claudeID is a call's id as Claude's API allows it. A call and its result come out the same.
func claudeID(id any) string { return notID.ReplaceAllString(str(id), "_") }

var finishes = map[string]string{"end_turn": "stop", "stop_sequence": "stop", "pause_turn": "stop", "tool_use": "tool_calls", "max_tokens": "length",
	"model_context_window_exceeded": "length", "schema_enforcement_failed": "length", "refusal": "content_filter"}

func finishOf(stop string) string { return first(finishes[stop], "stop") }

// chatUsage is Claude's count in OpenAI's form, where the prompt includes what was read from the cache.
func chatUsage(u obj) obj {
	cached := num(u["cache_read_input_tokens"])
	in, out := num(u["input_tokens"])+cached+num(u["cache_creation_input_tokens"]), num(u["output_tokens"])
	return obj{"prompt_tokens": in, "completion_tokens": out, "total_tokens": in + out, "prompt_tokens_details": obj{"cached_tokens": cached}}
}

// FromMessage makes a whole Claude message into a chat completion.
func FromMessage(body []byte, model string) ([]byte, error) {
	in, err := decode(body)
	if err != nil {
		return nil, err
	}
	var text, thought strings.Builder
	calls := []any{}
	for _, b := range asList(in["content"]) {
		switch b["type"] {
		case "text":
			text.WriteString(str(b["text"]))
		case "thinking":
			thought.WriteString(str(b["thinking"]))
		case "tool_use":
			calls = append(calls, obj{"id": orNew(str(b["id"])), "type": "function", "function": obj{"name": str(b["name"]), "arguments": arguments(b["input"])}})
		}
	}
	message := obj{"role": "assistant", "content": nil}
	if text.Len() > 0 || len(calls) == 0 {
		message["content"] = text.String()
	}
	if thought.Len() > 0 {
		message["reasoning_content"] = thought.String()
	}
	if len(calls) > 0 {
		message["tool_calls"] = calls
	}
	return encode(obj{"id": chatID(in["id"]), "object": "chat.completion", "created": time.Now().Unix(), "model": model,
		"choices": []any{obj{"index": 0, "message": message, "logprobs": nil, "finish_reason": finishOf(str(in["stop_reason"]))}}, "usage": chatUsage(asObj(in["usage"]))}), nil
}

func arguments(input any) string {
	if asObj(input) == nil {
		return "{}"
	}
	return string(encode(input))
}

func chatID(id any) string {
	if s := str(id); s != "" {
		return "chatcmpl-" + strings.TrimPrefix(strings.TrimPrefix(s, "msg_"), "resp_")
	}
	return newID("chatcmpl-")
}

// chunks writes a streamed chat completion.
type chunks struct {
	model string
	usage bool // the client wants it said at the end
	id    string
	at    int64
	ended bool
}

func newChunks(model string, usage bool) chunks {
	return chunks{model: model, usage: usage, at: time.Now().Unix()}
}

func (s *chunks) chunk(out *bytes.Buffer, choices []any, usage any) {
	c := obj{"id": s.id, "object": "chat.completion.chunk", "created": s.at, "model": s.model, "choices": choices}
	if usage != nil {
		c["usage"] = usage
	}
	out.WriteString("data: ")
	out.Write(encode(c))
	out.WriteString("\n\n")
}

func (s *chunks) delta(out *bytes.Buffer, delta obj, finish any) {
	s.chunk(out, []any{obj{"index": 0, "delta": delta, "logprobs": nil, "finish_reason": finish}}, nil)
}

func (s *chunks) start(out *bytes.Buffer, id any) {
	if s.id == "" {
		s.id = chatID(id)
		s.delta(out, obj{"role": "assistant", "content": ""}, nil)
	}
}

func (s *chunks) say(out *bytes.Buffer, as, text string) {
	if text != "" {
		s.delta(out, obj{as: text}, nil)
	}
}

// finish says why the answer stopped and, if asked, what it used.
func (s *chunks) finish(out *bytes.Buffer, why string, used obj) {
	s.ended = true
	s.delta(out, obj{}, why)
	if s.usage {
		s.chunk(out, []any{}, used)
	}
	out.WriteString("data: [DONE]\n\n")
}

func (s *chunks) fail(out *bytes.Buffer, said []byte) {
	s.ended = true
	out.WriteString("data: ")
	out.Write(Error("chat", 500, said))
	out.WriteString("\n\n")
}

// ChatStream makes Claude's events into a streamed chat completion, one event's data at a time.
type ChatStream struct {
	chunks
	stop  string
	used  obj
	calls int
	open  obj  // the call being written
	wrote bool // some of its arguments
}

func NewChatStream(model string, usage bool) *ChatStream {
	return &ChatStream{chunks: newChunks(model, usage), used: obj{}}
}

func (s *ChatStream) args(out *bytes.Buffer, text string) {
	s.wrote = true
	s.delta(out, obj{"tool_calls": []any{obj{"index": s.calls - 1, "function": obj{"arguments": text}}}}, nil)
}

// close ends a call. One without arguments, or whose server said them all at the start, has written none so far.
func (s *ChatStream) close(out *bytes.Buffer) {
	if s.open != nil && !s.wrote {
		s.args(out, arguments(s.open["input"]))
	}
	s.open = nil
}

func (s *ChatStream) count(v any) { // said in parts, and each figure is the whole so far
	for name, n := range asObj(v) {
		if n != nil {
			s.used[name] = n
		}
	}
}

// Data takes one event's data and returns the chunks it makes, if any.
func (s *ChatStream) Data(data []byte) []byte {
	if s.ended {
		return nil
	}
	e, err := decode(data)
	if err != nil {
		return nil
	}
	var out bytes.Buffer
	switch e["type"] {
	case "message_start":
		m := asObj(e["message"])
		s.count(m["usage"])
		s.start(&out, m["id"])
	case "content_block_start":
		s.start(&out, nil)
		s.close(&out)
		switch b := asObj(e["content_block"]); b["type"] {
		case "tool_use":
			s.open, s.wrote = b, false
			s.calls++
			s.delta(&out, obj{"tool_calls": []any{obj{"index": s.calls - 1, "id": orNew(str(b["id"])), "type": "function", "function": obj{"name": str(b["name"]), "arguments": ""}}}}, nil)
		case "text":
			s.say(&out, "content", str(b["text"]))
		case "thinking":
			s.say(&out, "reasoning_content", str(b["thinking"]))
		}
	case "content_block_delta":
		s.start(&out, nil)
		switch d := asObj(e["delta"]); d["type"] {
		case "text_delta":
			s.say(&out, "content", str(d["text"]))
		case "thinking_delta":
			s.say(&out, "reasoning_content", str(d["thinking"]))
		case "input_json_delta":
			if t := str(d["partial_json"]); t != "" && s.open != nil { // a tool the server runs itself is not the client's
				s.args(&out, t)
			}
		}
	case "content_block_stop":
		s.close(&out)
	case "message_delta":
		s.count(e["usage"])
		s.stop = first(str(asObj(e["delta"])["stop_reason"]), s.stop)
	case "message_stop":
		return s.End()
	case "error":
		s.fail(&out, data)
	}
	return out.Bytes()
}

func (s *ChatStream) End() []byte {
	if s.ended {
		return nil
	}
	var out bytes.Buffer
	s.start(&out, nil)
	if s.stop == "tool_use" { // a call cut off by anything else isn't whole, and must not look it
		s.close(&out)
	}
	s.finish(&out, finishOf(s.stop), chatUsage(s.used))
	return out.Bytes()
}

// Events turns one API's streamed answer into another's.
type Events interface {
	Data([]byte) []byte
	End() []byte
}

// Through is a stream translated twice: what the first makes, the second takes.
func Through(a, b Events) Events { return &through{a, b} }

type through struct{ a, b Events }

func (t *through) pass(made []byte) []byte {
	var out []byte
	for _, line := range bytes.Split(made, []byte("\n")) {
		if data, is := bytes.CutPrefix(line, []byte("data: ")); is {
			out = append(out, t.b.Data(data)...)
		}
	}
	return out
}

func (t *through) Data(data []byte) []byte { return t.pass(t.a.Data(data)) }
func (t *through) End() []byte             { return append(t.pass(t.a.End()), t.b.End()...) }

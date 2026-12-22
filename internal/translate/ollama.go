package translate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Ollama's own API, for tools that speak nothing else. Its requests become OpenAI's, and OpenAI's answers become its lines.

// Asked is a request in Ollama's API, made into OpenAI's.
type Asked struct {
	Model  string
	Stream bool
	Kind   string // "chat", "generate", "embed" or "embeddings"
	API    string // of ours: "chat", "completions" or "embeddings"
	Body   []byte
	Empty  bool // it says nothing: Ollama's way to have a model loaded ahead of time
}

// FromOllama reads a request that came to /api/KIND.
func FromOllama(kind string, body []byte) (*Asked, error) {
	in, err := decode(body)
	if err != nil {
		return nil, errors.New("the request isn't JSON")
	}
	a := &Asked{Kind: kind, API: "chat", Model: first(str(in["model"]), str(in["name"])), Stream: in["stream"] != false}
	if a.Model == "" {
		return nil, errors.New("model is required")
	}
	out := obj{"model": a.Model}
	switch kind {
	case "embed", "embeddings":
		a.API, a.Stream = "embeddings", false
		out["input"], out["encoding_format"] = in["input"], "float"
		if kind == "embeddings" {
			out["input"] = str(in["prompt"])
		}
		if n := num(in["dimensions"]); n > 0 {
			out["dimensions"] = n
		}
		a.Body = encode(out)
		return a, nil
	case "chat":
		messages, err := ollamaMessages(in["messages"])
		if err != nil {
			return nil, err
		}
		a.Empty, out["messages"] = len(messages) == 0, messages
		if tools, _ := in["tools"].([]any); len(tools) > 0 {
			out["tools"] = tools // the same as OpenAI's
		}
	case "generate":
		prompt, suffix := str(in["prompt"]), str(in["suffix"])
		a.Empty = prompt == "" && suffix == ""
		if in["raw"] == true || suffix != "" { // text to go on from, with no chat around it
			a.API, out["prompt"] = "completions", prompt
			if suffix != "" {
				out["suffix"] = suffix
			}
			break
		}
		messages := []any{}
		if system := str(in["system"]); system != "" {
			messages = append(messages, obj{"role": "system", "content": system})
		}
		out["messages"] = append(messages, obj{"role": "user", "content": withImages(prompt, in["images"])})
	}
	options := asObj(in["options"])
	for from, to := range map[string]string{"temperature": "temperature", "top_p": "top_p", "top_k": "top_k", "min_p": "min_p", "seed": "seed", "presence_penalty": "presence_penalty", "frequency_penalty": "frequency_penalty"} {
		if v, ok := options[from].(json.Number); ok {
			out[to] = v
		}
	}
	if n := num(options["num_predict"]); n > 0 {
		out["max_tokens"] = n
	}
	switch s := options["stop"].(type) {
	case string:
		out["stop"] = []any{s}
	case []any:
		if len(s) > 0 {
			out["stop"] = s[:min(4, len(s))]
		}
	}
	switch f := in["format"].(type) {
	case string:
		if f == "json" {
			out["response_format"] = obj{"type": "json_object"}
		}
	case obj:
		out["response_format"] = obj{"type": "json_schema", "json_schema": obj{"name": "answer", "schema": f}}
	}
	switch think := in["think"].(type) {
	case string:
		if think != "" {
			out["reasoning_effort"] = think
		}
	case bool:
		if !think { // the two names chat templates have for it
			out["chat_template_kwargs"] = obj{"enable_thinking": false, "thinking": false}
		}
	}
	if a.Stream {
		out["stream"], out["stream_options"] = true, obj{"include_usage": true}
	}
	a.Body = encode(out)
	return a, nil
}

// ollamaMessages gives calls and their results the ids Ollama's clients leave out. They come from a message's place in the
// conversation, so the next turn has the same ones and the model's cache still fits.
func ollamaMessages(v any) ([]any, error) {
	type call struct{ id, name string }
	var open []call
	out := []any{}
	list, _ := v.([]any)
	for i, x := range list {
		m := asObj(x)
		role, content := strings.ToLower(str(m["role"])), str(m["content"])
		switch role {
		case "assistant":
			o := obj{"role": role, "content": content}
			if t := str(m["thinking"]); t != "" {
				o["reasoning_content"] = t
			}
			calls := []any{}
			open = nil
			for j, c := range asList(m["tool_calls"]) {
				fn := asObj(c["function"])
				id, args := first(str(c["id"]), "call_"+strconv.Itoa(i)+"_"+strconv.Itoa(j)), fn["arguments"]
				if args == nil {
					args = obj{}
				}
				text, is := args.(string)
				if !is {
					text = string(encode(args))
				}
				open = append(open, call{id, str(fn["name"])})
				calls = append(calls, obj{"id": id, "type": "function", "function": obj{"name": str(fn["name"]), "arguments": text}})
			}
			if len(calls) > 0 {
				o["tool_calls"] = calls
			}
			out = append(out, o)
		case "tool":
			id, name, at := str(m["tool_call_id"]), first(str(m["tool_name"]), str(m["name"])), 0
			for j, c := range open { // by its id, else by its tool's name, else the first still open
				if (id != "" && c.id == id) || (id == "" && name != "" && c.name == name) {
					at = j
					break
				}
			}
			if at < len(open) {
				id = first(id, open[at].id)
				open = append(open[:at:at], open[at+1:]...)
			}
			if id == "" {
				return nil, errors.New("a tool's result came without the call it answers")
			}
			out = append(out, obj{"role": role, "tool_call_id": id, "content": content})
		case "system", "user", "developer":
			out = append(out, obj{"role": role, "content": withImages(content, m["images"])})
		default:
			return nil, fmt.Errorf("a message has the role %q", role)
		}
	}
	return out, nil
}

// withImages puts pictures beside a text. Ollama sends them as bare base64.
func withImages(text string, images any) any {
	list, _ := images.([]any)
	if len(list) == 0 {
		return text
	}
	parts := []any{}
	if text != "" {
		parts = append(parts, obj{"type": "text", "text": text})
	}
	for _, i := range list {
		data := str(i)
		if !strings.HasPrefix(data, "data:") {
			kind := "png"
			for start, is := range map[string]string{"/9j/": "jpeg", "R0lG": "gif", "UklG": "webp"} {
				if strings.HasPrefix(data, start) {
					kind = is
				}
			}
			data = "data:image/" + kind + ";base64," + data
		}
		parts = append(parts, obj{"type": "image_url", "image_url": obj{"url": data}})
	}
	return parts
}

// ToOllama makes the answers to a request into Ollama's.
type ToOllama struct {
	asked *Asked
	began time.Time
	first time.Time
	calls []*used
	why   string
	in    int
	hit   int
	out   int
	over  bool
}

type used struct {
	id, name string
	args     strings.Builder
}

func NewToOllama(a *Asked) *ToOllama { return &ToOllama{asked: a, began: time.Now()} }

func (o *ToOllama) line(text, thought string, calls []any) obj {
	l := obj{"model": o.asked.Model, "created_at": time.Now().UTC().Format(time.RFC3339Nano), "done": false}
	if o.asked.Kind == "generate" {
		l["response"] = text
		if thought != "" {
			l["thinking"] = thought
		}
		return l
	}
	m := obj{"role": "assistant", "content": text}
	if thought != "" {
		m["thinking"] = thought
	}
	if len(calls) > 0 {
		m["tool_calls"] = calls
	}
	l["message"] = m
	return l
}

func (o *ToOllama) finish(l obj) obj {
	now := time.Now()
	if o.first.IsZero() {
		o.first = now
	}
	reason := "stop"
	if o.why == "length" {
		reason = "length"
	}
	l["done"], l["done_reason"] = true, reason
	l["total_duration"], l["load_duration"] = now.Sub(o.began).Nanoseconds(), 0
	l["prompt_eval_count"], l["prompt_eval_duration"] = o.in, o.first.Sub(o.began).Nanoseconds()
	l["eval_count"], l["eval_duration"] = o.out, now.Sub(o.first).Nanoseconds()
	if o.hit > 0 {
		l["prompt_eval_cached_count"] = o.hit
	}
	return l
}

func (o *ToOllama) read(usage any) {
	if u := asObj(usage); u != nil {
		o.in, o.out = max(o.in, num(u["prompt_tokens"])), max(o.out, num(u["completion_tokens"]))
		o.hit = max(o.hit, num(asObj(u["prompt_tokens_details"])["cached_tokens"]))
	}
}

func (o *ToOllama) tools() []any {
	calls := []any{}
	for i, c := range o.calls {
		calls = append(calls, obj{"id": orNew(c.id), "function": obj{"index": i, "name": c.name, "arguments": input(c.args.String())}})
	}
	return calls
}

// Alive is a line that says nothing, for a client that waits.
func (o *ToOllama) Alive() []byte { return append(encode(o.line("", "", nil)), '\n') }

// Data takes the data of one event of a streamed answer and gives back the lines it makes, if any.
func (o *ToOllama) Data(data []byte) []byte {
	if o.over {
		return nil
	}
	if string(data) == "[DONE]" {
		o.over = true
		var b bytes.Buffer
		if calls := o.tools(); len(calls) > 0 {
			b.Write(append(encode(o.line("", "", calls)), '\n'))
		}
		b.Write(append(encode(o.finish(o.line("", "", nil))), '\n'))
		return b.Bytes()
	}
	in, err := decode(data)
	if err != nil {
		return nil
	}
	if e := in["error"]; e != nil {
		o.over = true
		return append(OllamaError(data), '\n')
	}
	o.read(in["usage"])
	choices := asList(in["choices"])
	if len(choices) == 0 {
		return nil
	}
	delta := asObj(choices[0]["delta"])
	o.why = first(str(choices[0]["finish_reason"]), o.why)
	for _, c := range asList(delta["tool_calls"]) {
		at := num(c["index"])
		if at < 0 || at > 256 {
			continue
		}
		for len(o.calls) <= at {
			o.calls = append(o.calls, &used{})
		}
		fn := asObj(c["function"])
		o.calls[at].id = first(o.calls[at].id, str(c["id"]))
		o.calls[at].name += str(fn["name"])
		o.calls[at].args.WriteString(str(fn["arguments"]))
	}
	text, thought := first(str(delta["content"]), str(choices[0]["text"])), thoughtOf(delta)
	if o.first.IsZero() && (text != "" || thought != "" || len(o.calls) > 0) {
		o.first = time.Now()
	}
	if text == "" && thought == "" {
		return nil
	}
	return append(encode(o.line(text, thought, nil)), '\n')
}

// Whole makes an answer that came in one piece into Ollama's.
func (o *ToOllama) Whole(body []byte) ([]byte, error) {
	if o.asked.API == "embeddings" {
		return o.embedded(body)
	}
	in, err := decode(body)
	if err != nil {
		return nil, err
	}
	o.read(in["usage"])
	var choice obj
	if choices := asList(in["choices"]); len(choices) > 0 {
		choice = choices[0]
	}
	o.why = str(choice["finish_reason"])
	message := asObj(choice["message"])
	for _, c := range asList(message["tool_calls"]) {
		fn := asObj(c["function"])
		k := &used{id: str(c["id"]), name: str(fn["name"])}
		k.args.WriteString(str(fn["arguments"]))
		o.calls = append(o.calls, k)
	}
	return encode(o.finish(o.line(first(str(message["content"]), str(choice["text"])), thoughtOf(message), o.tools()))), nil
}

func (o *ToOllama) embedded(body []byte) ([]byte, error) {
	var in struct {
		Data []struct {
			Index     int             `json:"index"`
			Embedding json.RawMessage `json:"embedding"`
		} `json:"data"`
		Usage struct {
			Prompt int `json:"prompt_tokens"`
			Total  int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, err
	}
	list := make([]json.RawMessage, len(in.Data))
	for i, d := range in.Data {
		if d.Index < 0 || d.Index >= len(list) || list[d.Index] != nil {
			d.Index = i
		}
		list[d.Index] = d.Embedding
	}
	if o.asked.Kind == "embeddings" {
		if len(list) == 0 {
			return nil, errors.New("there is no embedding in the answer")
		}
		return encode(obj{"embedding": list[0]}), nil
	}
	return encode(obj{"model": o.asked.Model, "embeddings": list, "total_duration": time.Since(o.began).Nanoseconds(), "load_duration": 0, "prompt_eval_count": max(in.Usage.Prompt, in.Usage.Total)}), nil
}

// Loaded is the answer to a request that says nothing.
func (o *ToOllama) Loaded() []byte {
	l := o.line("", "", nil)
	l["done"], l["done_reason"] = true, "load"
	return append(encode(l), '\n')
}

// OllamaError is an error in Ollama's words, from one in OpenAI's.
func OllamaError(body []byte) []byte {
	in, _ := decode(body)
	return encode(obj{"error": first(str(asObj(in["error"])["message"]), str(in["error"]), strings.TrimSpace(string(body[:min(500, len(body))])), "The model refused the request.")})
}

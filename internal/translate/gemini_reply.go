package translate

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
)

// Gemini passes text on as it comes, but holds calls until their JSON is complete.
// Chat's usage-only chunk often comes after the finish reason; Gemini puts them together.
type Gemini struct {
	model       string
	thoughts    bool
	calls       map[int]*call
	finish      string
	usage       obj
	seen, ended bool
}

func (g *Gemini) Whole(body []byte) ([]byte, error) { return g.read(body, true) }

// Data returns the JSON for a Gemini SSE event, or nothing for an unfinished call.
func (g *Gemini) Data(data []byte) ([]byte, error) {
	if g.ended {
		return nil, nil
	}
	if string(data) == "[DONE]" {
		return g.answer(nil, true)
	}
	return g.read(data, false)
}

var badGeminiReply = errors.New("the model's answer could not be read as a chat completion")

func (g *Gemini) read(data []byte, whole bool) ([]byte, error) {
	chunk, err := decode(data)
	if err != nil || chunk == nil {
		return nil, badGeminiReply
	}
	if e := chunk["error"]; e != nil {
		return nil, errors.New(first(str(asObj(e)["message"]), str(e), "the model stopped with an error"))
	}
	if u := asObj(chunk["usage"]); u != nil {
		in, out := num(u["prompt_tokens"]), num(u["completion_tokens"])
		thought := num(asObj(u["completion_tokens_details"])["reasoning_tokens"])
		g.usage = obj{"promptTokenCount": in, "candidatesTokenCount": max(0, out-thought), "totalTokenCount": max(in+out, num(u["total_tokens"]))}
		if thought > 0 {
			g.usage["thoughtsTokenCount"] = thought
		}
		if cached := num(asObj(u["prompt_tokens_details"])["cached_tokens"]); cached > 0 {
			g.usage["cachedContentTokenCount"] = cached
		}
	}
	choices, _ := chunk["choices"].([]any)
	if len(choices) == 0 && !whole && chunk["usage"] != nil {
		return nil, nil
	}
	if len(choices) != 1 {
		return nil, badGeminiReply
	}
	choice := asObj(choices[0])
	g.finish = first(str(choice["finish_reason"]), g.finish)
	message := asObj(choice["delta"])
	if whole {
		message = asObj(choice["message"])
	}
	if (message == nil && g.finish == "") || message["function_call"] != nil || message["audio"] != nil {
		return nil, badGeminiReply
	}
	g.seen = true
	var parts []obj
	if t := thoughtOf(message); g.thoughts && t != "" {
		parts = append(parts, obj{"text": t, "thought": true})
	}
	if text := first(str(message["content"]), str(message["refusal"])); text != "" {
		parts = append(parts, obj{"text": text})
	} else if message["content"] != nil && message["content"] != "" {
		return nil, badGeminiReply
	}
	if v := message["tool_calls"]; v != nil {
		list, ok := v.([]any)
		if !ok {
			return nil, badGeminiReply
		}
		if g.calls == nil {
			g.calls = map[int]*call{}
		}
		for i, elem := range list {
			c := asObj(elem)
			fn := asObj(c["function"])
			if fn == nil {
				return nil, badGeminiReply
			}
			if !whole && c["index"] != nil {
				index, ok := c["index"].(json.Number)
				n, err := index.Int64()
				if !ok || err != nil || n < 0 {
					return nil, badGeminiReply
				}
				i = int(n)
			}
			k := g.calls[i]
			if k == nil {
				k = &call{}
				g.calls[i] = k
			}
			if id := str(c["id"]); id != "" {
				if k.id != "" && k.id != id {
					return nil, badGeminiReply
				}
				k.id = id
			}
			if name := str(fn["name"]); k.name != name {
				k.name += name
			}
			if args := fn["arguments"]; args != nil {
				s, ok := args.(string)
				if !ok {
					return nil, badGeminiReply
				}
				k.args.WriteString(s)
			}
		}
	}
	return g.answer(parts, whole)
}

func (g *Gemini) answer(parts []obj, last bool) ([]byte, error) {
	if !last && len(parts) == 0 {
		return nil, nil
	}
	if !g.seen {
		return nil, badGeminiReply
	}
	candidate := obj{"index": 0}
	answer := obj{"modelVersion": g.model, "candidates": []obj{candidate}}
	if last {
		g.ended = true
		if g.usage != nil {
			answer["usageMetadata"] = g.usage
		}
		switch g.finish {
		case "length":
			candidate["finishReason"] = "MAX_TOKENS"
		case "content_filter":
			candidate["finishReason"] = "SAFETY"
		case "stop", "tool_calls", "function_call", "":
			if (g.finish == "tool_calls" || g.finish == "function_call") && len(g.calls) == 0 {
				return nil, badGeminiReply
			}
			candidate["finishReason"] = "STOP"
			for _, i := range slices.Sorted(maps.Keys(g.calls)) {
				c := g.calls[i]
				args := json.RawMessage(bytes.TrimSpace([]byte(c.args.String())))
				if len(args) == 0 {
					args = json.RawMessage(`{}`)
				}
				if c.name == "" || args[0] != '{' || !json.Valid(args) {
					return nil, errors.New("the model returned an invalid function call")
				}
				f := obj{"name": c.name, "args": args}
				if c.id != "" {
					f["id"] = c.id
				}
				parts = append(parts, obj{"functionCall": f})
			}
		default:
			candidate["finishReason"] = "OTHER"
		}
	}
	if len(parts) > 0 {
		candidate["content"] = obj{"role": "model", "parts": parts}
	}
	return encode(answer), nil
}

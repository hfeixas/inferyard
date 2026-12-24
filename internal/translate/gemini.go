package translate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// FromGemini translates one GenerateContent request and prepares to translate its answer.
func FromGemini(body []byte, model string, stream bool) ([]byte, *Gemini, error) {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var in obj
	if d.Decode(&in) != nil || len(bytes.TrimSpace(body[d.InputOffset():])) != 0 {
		return nil, nil, errors.New("the request isn't JSON")
	}
	if err := geminiFields(in, "contents", "systemInstruction", "tools", "toolConfig", "generationConfig", "safetySettings", "model"); err != nil {
		return nil, nil, err
	}
	if m := in["model"]; m != nil && m != "" && m != model && m != "models/"+model {
		return nil, nil, errors.New("the request names a different model than the address")
	}
	if v := in["safetySettings"]; v != nil {
		if list, ok := v.([]any); !ok || len(list) > 0 {
			return nil, nil, errors.New("the chat API cannot enforce Gemini safetySettings")
		}
	}
	messages, err := geminiMessages(in)
	if err != nil {
		return nil, nil, err
	}
	out := obj{"model": model, "messages": messages}
	if err := geminiTools(in, out); err != nil {
		return nil, nil, err
	}
	g := &Gemini{model: model}
	if v := in["generationConfig"]; v != nil {
		if err := g.settings(asObj(v), out); err != nil {
			return nil, nil, err
		}
	}
	if stream {
		out["stream"], out["stream_options"] = true, obj{"include_usage": true}
	}
	return encode(out), g, nil
}

// Protobuf JSON accepts both lowerCamelCase and the original snake_case names.
// Only normalize protocol fields, never keys in arguments, results or JSON schemas.
func geminiFields(o obj, fields ...string) error {
	if o == nil {
		return errors.New("expected a Gemini object")
	}
	for k, v := range o {
		if slices.Contains(fields, k) {
			continue
		}
		flat := strings.ReplaceAll(k, "_", "")
		i := slices.IndexFunc(fields, func(name string) bool { return strings.EqualFold(name, flat) })
		if i < 0 {
			return fmt.Errorf("unsupported Gemini field %.64q", k)
		}
		if _, set := o[fields[i]]; set {
			return fmt.Errorf("repeated Gemini field %q", fields[i])
		}
		o[fields[i]] = v
		delete(o, k)
	}
	return nil
}

func (g *Gemini) settings(c, out obj) error {
	if err := geminiFields(c, "temperature", "topP", "topK", "maxOutputTokens", "seed", "frequencyPenalty", "presencePenalty", "stopSequences", "candidateCount", "responseModalities", "responseMimeType", "responseSchema", "responseJsonSchema", "thinkingConfig"); err != nil {
		return err
	}
	for from, to := range map[string]string{"temperature": "temperature", "topP": "top_p", "topK": "top_k", "maxOutputTokens": "max_tokens", "seed": "seed", "frequencyPenalty": "frequency_penalty", "presencePenalty": "presence_penalty"} {
		if v := c[from]; v != nil {
			if _, ok := v.(json.Number); !ok {
				return fmt.Errorf("%s must be a number", from)
			}
			out[to] = v
		}
	}
	if v := c["candidateCount"]; v != nil && v != json.Number("1") {
		return errors.New("only one Gemini candidate is supported")
	}
	if v := c["responseModalities"]; v != nil {
		if list, ok := v.([]any); !ok || len(list) > 1 || (len(list) == 1 && list[0] != "TEXT") {
			return errors.New("only TEXT responses are supported")
		}
	}
	if v := c["stopSequences"]; v != nil {
		list, ok := v.([]any)
		if !ok || slices.ContainsFunc(list, func(s any) bool { return str(s) == "" }) {
			return errors.New("stopSequences must be a list of strings")
		}
		if len(list) > 0 {
			out["stop"] = list
		}
	}
	schema, err := geminiSchema(c["responseSchema"], c["responseJsonSchema"])
	if err != nil {
		return err
	}
	switch c["responseMimeType"] {
	case nil, "application/json":
		if schema != nil {
			out["response_format"] = obj{"type": "json_schema", "json_schema": obj{"name": "answer", "schema": schema}}
		} else if c["responseMimeType"] != nil {
			out["response_format"] = obj{"type": "json_object"}
		}
	case "text/plain":
		if schema != nil {
			return errors.New("responseSchema needs a JSON response")
		}
	default:
		return errors.New("unsupported Gemini responseMimeType")
	}
	if c["thinkingConfig"] == nil {
		return nil
	}
	t := asObj(c["thinkingConfig"])
	if err := geminiFields(t, "thinkingBudget", "thinkingLevel", "includeThoughts"); err != nil {
		return err
	}
	if v := t["includeThoughts"]; v != nil {
		var ok bool
		if g.thoughts, ok = v.(bool); !ok {
			return errors.New("includeThoughts must be a boolean")
		}
	}
	level := strings.ToLower(str(t["thinkingLevel"]))
	if t["thinkingLevel"] != nil && level == "" {
		return errors.New("thinkingLevel must be a level")
	}
	if level == "thinking_level_unspecified" {
		level = ""
	}
	if v := t["thinkingBudget"]; v != nil {
		n, ok := v.(json.Number)
		budget, err := n.Int64()
		if !ok || err != nil || budget < -1 {
			return errors.New("thinkingBudget must be -1, zero or a positive integer")
		}
		if level != "" {
			return errors.New("set either thinkingBudget or thinkingLevel, not both")
		}
		switch budget {
		case -1:
			out["reasoning"] = obj{"enabled": true}
		case 0:
			level = "none"
		default:
			out["reasoning"] = obj{"enabled": true, "max_tokens": budget}
		}
	}
	switch level {
	case "":
	case "none", "off":
		out["reasoning_effort"], g.thoughts = "none", false
	case "minimal", "low", "medium", "high", "xhigh", "max":
		out["reasoning_effort"] = level
	default:
		return errors.New("unsupported thinkingLevel")
	}
	return nil
}

// The older Schema uses uppercase enum values for type; JsonSchema is already native.
func geminiSchema(proto, raw any) (obj, error) {
	if proto == nil && raw == nil {
		return nil, nil
	}
	if proto == nil && asObj(raw) != nil {
		return asObj(raw), nil
	}
	s := asObj(proto)
	if raw != nil || s == nil {
		return nil, errors.New("expected a single schema object")
	}
	lowerSchema(s)
	return s, nil
}

func lowerSchema(s obj) {
	if t := str(s["type"]); t != "" {
		s["type"] = strings.ToLower(t)
	}
	for _, v := range asObj(s["properties"]) {
		lowerSchema(asObj(v))
	}
	if items := asObj(s["items"]); items != nil {
		lowerSchema(items)
	}
	for _, v := range asList(s["anyOf"]) {
		lowerSchema(v)
	}
}

func geminiTools(in, out obj) error {
	var tools []obj
	groups, ok := in["tools"].([]any)
	if !ok && in["tools"] != nil {
		return errors.New("tools must be a list")
	}
	for _, v := range groups {
		group := asObj(v)
		if err := geminiFields(group, "functionDeclarations"); err != nil {
			return err
		}
		decls, ok := group["functionDeclarations"].([]any)
		if !ok {
			return errors.New("expected functionDeclarations")
		}
		for _, d := range decls {
			f := asObj(d)
			if err := geminiFields(f, "name", "description", "parameters", "parametersJsonSchema"); err != nil {
				return err
			}
			if str(f["name"]) == "" {
				return errors.New("a function declaration needs a name")
			}
			schema, err := geminiSchema(f["parameters"], f["parametersJsonSchema"])
			if err != nil {
				return err
			}
			if schema != nil {
				f["parameters"] = schema
			}
			delete(f, "parametersJsonSchema")
			tools = append(tools, obj{"type": "function", "function": f})
		}
	}
	if in["toolConfig"] != nil {
		config := asObj(in["toolConfig"])
		if err := geminiFields(config, "functionCallingConfig"); err != nil {
			return err
		}
		if config["functionCallingConfig"] != nil {
			c := asObj(config["functionCallingConfig"])
			if err := geminiFields(c, "mode", "allowedFunctionNames"); err != nil {
				return err
			}
			switch c["mode"] {
			case nil, "AUTO", "MODE_UNSPECIFIED":
				out["tool_choice"] = "auto"
			case "ANY":
				out["tool_choice"] = "required"
			case "NONE":
				out["tool_choice"] = "none"
			default:
				return errors.New("unsupported function calling mode")
			}
			if v := c["allowedFunctionNames"]; v != nil {
				names, ok := v.([]any)
				if !ok || (len(names) > 0 && c["mode"] != "ANY") {
					return errors.New("allowedFunctionNames needs mode ANY")
				}
				if len(names) > 0 {
					tools = slices.DeleteFunc(tools, func(t obj) bool { return !slices.Contains(names, asObj(t["function"])["name"]) })
					if len(tools) != len(names) {
						return errors.New("unknown or duplicate allowed function name")
					}
				}
			}
		}
	}
	if len(tools) > 0 {
		out["tools"] = tools
	} else if out["tool_choice"] == "required" {
		return errors.New("mode ANY needs function declarations")
	}
	return nil
}

// A Gemini functionResponse usually has just a name. Pair repeated calls in order,
// using a stable id when the model supplied none, so the next turn has the same prefix.
func geminiMessages(in obj) ([]obj, error) {
	contents, _ := in["contents"].([]any)
	if len(contents) == 0 {
		return nil, errors.New("contents must be a nonempty list")
	}
	var messages []obj
	type pending struct{ name, id string }
	var open []pending
	// The role supplied in systemInstruction is ignored by Gemini.
	for i := -1; i < len(contents); i++ {
		v := in["systemInstruction"]
		if i >= 0 {
			v = contents[i]
		} else if v == nil {
			continue
		}
		m := asObj(v)
		if err := geminiFields(m, "role", "parts"); err != nil {
			return nil, err
		}
		role := "system"
		if i >= 0 {
			switch m["role"] {
			case nil, "", "user", "function":
				role = "user"
			case "model":
				role = "assistant"
			default:
				return nil, errors.New("expected a user or model content")
			}
		}
		parts, _ := m["parts"].([]any)
		if len(parts) == 0 {
			return nil, errors.New("each content needs parts")
		}
		var text, thought []string
		var media, calls []obj
		for j, pv := range parts {
			p := asObj(pv)
			if err := geminiFields(p, "text", "thought", "inlineData", "functionCall", "functionResponse"); err != nil {
				return nil, err
			}
			think := p["thought"] == true
			if p["thought"] != nil && p["thought"] != false && (!think || role != "assistant" || p["text"] == nil) {
				return nil, errors.New("expected a model thought with text")
			}
			delete(p, "thought")
			if len(p) != 1 {
				return nil, errors.New("each Gemini part needs exactly one value")
			}
			switch {
			case p["text"] != nil:
				s, ok := p["text"].(string)
				if !ok {
					return nil, errors.New("expected a text string")
				}
				if think {
					thought = append(thought, s)
				} else if media != nil {
					media = append(media, obj{"type": "text", "text": s})
				} else {
					text = append(text, s)
				}
			case p["inlineData"] != nil && role == "user":
				img := asObj(p["inlineData"])
				if err := geminiFields(img, "mimeType", "data", "displayName"); err != nil {
					return nil, err
				}
				mime, data := str(img["mimeType"]), str(img["data"])
				if !strings.HasPrefix(mime, "image/") || data == "" {
					return nil, errors.New("inlineData needs an image MIME type and data")
				}
				for _, s := range text {
					media = append(media, obj{"type": "text", "text": s})
				}
				text = nil
				media = append(media, obj{"type": "image_url", "image_url": obj{"url": "data:" + mime + ";base64," + data}})
			case p["functionCall"] != nil && role == "assistant":
				f := asObj(p["functionCall"])
				if err := geminiFields(f, "id", "name", "args"); err != nil {
					return nil, err
				}
				name, id := str(f["name"]), str(f["id"])
				if f["id"] != nil && id == "" {
					return nil, errors.New("invalid functionCall id")
				}
				if id == "" {
					id = fmt.Sprintf("call_%d_%d", i, j)
				}
				if f["args"] == nil {
					f["args"] = obj{}
				}
				if name == "" || asObj(f["args"]) == nil || slices.ContainsFunc(open, func(c pending) bool { return c.id == id }) {
					return nil, errors.New("invalid or repeated functionCall")
				}
				open = append(open, pending{name, id})
				calls = append(calls, obj{"id": id, "type": "function", "function": obj{"name": name, "arguments": string(encode(f["args"]))}})
			case p["functionResponse"] != nil && role == "user" && len(text) == 0 && len(media) == 0:
				f := asObj(p["functionResponse"])
				if err := geminiFields(f, "id", "name", "response"); err != nil {
					return nil, err
				}
				name, id := str(f["name"]), str(f["id"])
				if f["id"] != nil && id == "" {
					return nil, errors.New("invalid functionResponse id")
				}
				at := slices.IndexFunc(open, func(c pending) bool { return c.name == name && (id == "" || c.id == id) })
				if at < 0 || asObj(f["response"]) == nil {
					return nil, errors.New("functionResponse needs a matching call and a response object")
				}
				messages = append(messages, obj{"role": "tool", "tool_call_id": open[at].id, "content": string(encode(f["response"]))})
				open = slices.Delete(open, at, at+1)
			default:
				return nil, errors.New("unsupported Gemini part or role")
			}
		}
		if len(text)+len(media)+len(thought)+len(calls) == 0 {
			continue
		}
		if len(open) != len(calls) {
			return nil, errors.New("a function call was not answered before the next turn")
		}
		msg := obj{"role": role, "content": strings.Join(text, "\n")}
		if len(media) > 0 {
			msg["content"] = media
		}
		if len(calls) > 0 {
			msg["tool_calls"] = calls
		}
		if len(thought) > 0 {
			msg["reasoning_content"] = strings.Join(thought, "\n")
		}
		messages = append(messages, msg)
	}
	if len(open) > 0 {
		return nil, errors.New("missing functionResponse")
	}
	return messages, nil
}

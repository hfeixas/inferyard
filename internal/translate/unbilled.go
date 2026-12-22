package translate

import (
	"bytes"
	"encoding/json"
	"strings"
)

const billing = "x-anthropic-billing-header:"

// Unbilled is a Messages request without the line that Claude Code puts before its system prompt for Anthropic's billing.
// It holds a code made from the first message, so with it no two conversations begin alike, and a server that keeps
// prompts in a cache reads all of the instructions and tools again for each new one.
func Unbilled(body []byte) []byte {
	if !bytes.Contains(body, []byte(billing)) {
		return body
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return body
	}
	var text string
	var blocks []map[string]json.RawMessage
	switch {
	case json.Unmarshal(top["system"], &text) == nil:
		rest, is := pastBilling(text)
		if !is {
			return body
		}
		top["system"] = plain(rest)
	case json.Unmarshal(top["system"], &blocks) == nil && len(blocks) > 0 && json.Unmarshal(blocks[0]["text"], &text) == nil:
		rest, is := pastBilling(text)
		if !is {
			return body
		}
		if blocks[0]["text"] = plain(rest); rest == "" {
			blocks = blocks[1:]
		}
		top["system"] = plain(blocks)
	default:
		return body
	}
	if made := plain(top); made != nil {
		return made
	}
	return body
}

// pastBilling is a text after that line, if it begins with it.
func pastBilling(text string) (rest string, is bool) {
	if !strings.HasPrefix(text, billing) {
		return text, false
	}
	_, rest, _ = strings.Cut(text, "\n")
	return strings.TrimLeft(rest, "\n"), true
}

// plain is JSON with <, > and & as they are.
func plain(v any) []byte {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	if e.Encode(v) != nil {
		return nil
	}
	return bytes.TrimSpace(out.Bytes())
}

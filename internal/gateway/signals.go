package gateway

import (
	"bytes"
	"encoding/json"
	"strings"
)

// responseSignals follows one answer, before any translation. A call's position
// survives argument fragments and the final snapshot. Never keep ids or names.
type responseSignals struct {
	calls map[[2]int]int // choice and position -> bytes matched of the MCP prefix, -1 for a mismatch
}

func (s *responseSignals) call(r *Record, choice, position int, kind, name string) {
	if choice < 0 || position < 0 {
		return
	}
	if s.calls == nil {
		s.calls = make(map[[2]int]int)
	}
	key := [2]int{choice, position}
	matched, seen := s.calls[key]
	if !seen {
		r.Tools = true
		r.ToolCalls++
	}
	// Chat can split the function name itself across deltas. A later item
	// can also give the whole name, or tell us explicitly that this is MCP.
	const prefix = "mcp__"
	if matched == len(prefix) {
		return
	}
	switch {
	case kind == "mcp" || kind == "mcp_call" || kind == "mcp_tool_use" || kind == "mcp_tool_call",
		strings.HasPrefix(name, prefix), matched >= 0 && strings.HasPrefix(name, prefix[matched:]):
		matched = len(prefix)
		r.MCPCalls++
	case matched >= 0 && strings.HasPrefix(prefix[matched:], name):
		matched += len(name)
	default:
		matched = -1
	}
	s.calls[key] = matched
}

// thoughtPresent reads only whether a Chat reasoning field has any output.
type thoughtPresent bool

func (p *thoughtPresent) UnmarshalJSON(data []byte) error {
	*p = data[0] == '"' && len(data) > 2 || data[0] == '[' && len(bytes.TrimSpace(data[1:len(data)-1])) > 0
	return nil
}

type signalItem struct {
	Type string
	Name string
}

func (s *responseSignals) item(r *Record, position int, item signalItem) {
	switch item.Type {
	case "thinking", "redacted_thinking", "reasoning":
		r.Reasoning = true
	case "tool_use", "server_tool_use", "mcp_tool_use", "mcp_call", "mcp_tool_call",
		"function_call", "custom_tool_call", "web_search_call", "file_search_call", "computer_call",
		"code_interpreter_call", "image_generation_call", "shell_call", "local_shell_call", "apply_patch_call", "tool_search_call":
		s.call(r, 0, position, item.Type, item.Name)
	}
}

// Only Anthropic puts an object here. Don't decode Responses text or arguments.
type blockDelta string

func (d *blockDelta) UnmarshalJSON(data []byte) error {
	if data[0] != '{' {
		return nil
	}
	var block struct{ Type string }
	if err := json.Unmarshal(data, &block); err != nil {
		return err
	}
	*d = blockDelta(block.Type)
	return nil
}

type signalChat struct {
	Reasoning thoughtPresent
	Content   thoughtPresent `json:"reasoning_content"`
	Details   thoughtPresent `json:"reasoning_details"`
	Thinking  thoughtPresent
	Function  *signalItem `json:"function_call"`
	Calls     []struct {
		Index *int
		signalItem
		Function, Custom signalItem
	} `json:"tool_calls"`
}

func signalIndex(index *int, fallback int) int {
	if index != nil {
		return *index
	}
	return fallback
}

func (s *responseSignals) chat(r *Record, choice int, m *signalChat) {
	if m == nil {
		return
	}
	if m.Reasoning || m.Content || m.Details || m.Thinking {
		r.Reasoning = true
	}
	if f := m.Function; f != nil {
		s.call(r, choice, 0, f.Type, f.Name)
	}
	for i, c := range m.Calls {
		s.call(r, choice, signalIndex(c.Index, i), c.Type, first(c.Function.Name, c.Custom.Name, c.Name))
	}
}

// Ordinary text deltas, and further thoughts once seen, need no JSON decode.
// A match only warrants a look; words inside an answer are never evidence.
func mayHaveSignals(data []byte, sawThought bool) bool {
	if bytes.Contains(data, []byte("_call")) || bytes.Contains(data, []byte("tool_use")) ||
		bytes.Contains(data, []byte("input_json_delta")) || bytes.Contains(data, []byte("functionCall")) {
		return true
	}
	if sawThought {
		return bytes.Contains(data, []byte("reasoning_tokens")) || bytes.Contains(data, []byte("thinking_tokens")) || bytes.Contains(data, []byte("thoughtsTokenCount"))
	}
	return bytes.Contains(data, []byte("reasoning")) || bytes.Contains(data, []byte("thinking")) || bytes.Contains(data, []byte("thought"))
}

func (s *responseSignals) observe(data []byte, r *Record) {
	if !mayHaveSignals(data, r.Reasoning) {
		return
	}
	type details struct {
		Reasoning int `json:"reasoning_tokens"`
	}
	type usage struct {
		details
		Thinking   int     `json:"thinking_tokens"`
		Completion details `json:"completion_tokens_details"`
		Output     details `json:"output_tokens_details"`
	}
	var e struct {
		Type    string
		Status  string
		Error   *struct{}
		Usage   usage
		Choices []struct {
			Index          *int
			Delta, Message *signalChat
		}
		Output      []signalItem
		OutputIndex int `json:"output_index"`
		Item        signalItem
		Response    struct {
			Status string
			Error  *struct{}
			Output []signalItem
			Usage  usage
		}
		Index   int
		Block   signalItem `json:"content_block"`
		Delta   blockDelta
		Content []signalItem
		Message struct {
			Content []signalItem
			Usage   usage
		}
		UsageMetadata struct{ ThoughtsTokenCount int }
		Candidates    []struct {
			Index   *int
			Content struct {
				Parts []struct {
					Thought      bool
					FunctionCall *signalItem
				}
			}
		}
	}
	if json.Unmarshal(data, &e) != nil || e.Error != nil || e.Response.Error != nil ||
		e.Type == "error" || e.Type == "response.failed" || e.Status == "failed" || e.Response.Status == "failed" {
		return
	}
	for _, u := range []usage{e.Usage, e.Response.Usage, e.Message.Usage} {
		r.ReasoningTokens = max(r.ReasoningTokens, u.Reasoning, u.Thinking, u.Completion.Reasoning, u.Output.Reasoning)
	}
	r.ReasoningTokens = max(r.ReasoningTokens, e.UsageMetadata.ThoughtsTokenCount)
	r.Reasoning = r.Reasoning || r.ReasoningTokens > 0
	for i, c := range e.Choices {
		choice := signalIndex(c.Index, i)
		s.chat(r, choice, c.Delta)
		s.chat(r, choice, c.Message)
	}
	for _, items := range [][]signalItem{e.Output, e.Response.Output, e.Content, e.Message.Content} {
		for i, item := range items {
			s.item(r, i, item)
		}
	}
	switch e.Type {
	case "content_block_start":
		s.item(r, e.Index, e.Block)
	case "content_block_delta":
		switch e.Delta {
		case "thinking_delta":
			r.Reasoning = true
		case "input_json_delta":
			s.call(r, 0, e.Index, "", "")
		}
	case "response.output_item.added", "response.output_item.done":
		s.item(r, e.OutputIndex, e.Item)
	case "response.reasoning_text.delta", "response.reasoning_text.done", "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done":
		r.Reasoning = true
	case "response.function_call_arguments.delta", "response.function_call_arguments.done", "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
		s.call(r, 0, e.OutputIndex, "", "")
	case "response.mcp_call_arguments.delta", "response.mcp_call_arguments.done", "response.mcp_call.in_progress", "response.mcp_call.completed", "response.mcp_call.failed":
		s.call(r, 0, e.OutputIndex, "mcp_call", "")
	}
	for i, c := range e.Candidates {
		position := 0
		for _, part := range c.Content.Parts {
			r.Reasoning = r.Reasoning || part.Thought
			if f := part.FunctionCall; f != nil {
				s.call(r, signalIndex(c.Index, i), position, f.Type, f.Name)
				position++
			}
		}
	}
}

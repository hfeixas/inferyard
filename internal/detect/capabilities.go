package detect

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
)

// Reasoning is what the model says about thinking. No Efforts means it didn't
// give a ladder, not that all efforts work. A nil *Reasoning means it didn't say.
type Reasoning struct {
	Supported bool     `json:"supported"`
	Efforts   []string `json:"efforts,omitempty"`
	Default   string   `json:"default,omitempty"`
	Required  bool     `json:"required,omitempty"`
	// Messages servers can advertise adaptive thinking but reject manual budgets.
	AdaptiveOnly bool `json:"adaptiveOnly,omitempty"`
}

// The same limits turn up on the model, inside its metadata, and in an
// OpenRouter top_provider or a proxy's limit(s) object.
type tokenLimits struct {
	MaxModelLen      int `json:"max_model_len"`
	ContextLength    int `json:"context_length"`
	ContextWindow    int `json:"context_window"`
	MaxContextWindow int `json:"max_context_window"`
	MaxInput         int `json:"max_input_tokens"`
	MaxContext       int `json:"max_context_length"`
	MaxTotal         int `json:"max_total_tokens"`
	MaxInputLength   int `json:"max_input_length"`
	MaxSequence      int `json:"max_seq_len"`
	SequenceLength   int `json:"max_seq_length"`
	MaxContextTokens int `json:"max_context_tokens"`
	MaxPositions     int `json:"max_position_embeddings"`
	InputLimit       int `json:"input_token_limit"`
	GoogleInput      int `json:"inputTokenLimit"`
	Context          int `json:"context"`
	Window           int `json:"contextWindow"`
	Input            int `json:"input"`
	Ctx              int `json:"n_ctx"`
	CtxTrain         int `json:"n_ctx_train"`
	MaxOutput        int `json:"max_output_tokens"`
	MaxOutputTokens  int `json:"maxOutputTokens"`
	MaxCompletion    int `json:"max_completion_tokens"`
	MaxOutputLength  int `json:"max_output_length"`
	MaxNew           int `json:"max_new_tokens"`
	OutputLimit      int `json:"output_token_limit"`
	GoogleOutput     int `json:"outputTokenLimit"`
	Output           int `json:"output"`
	OutputTokens     int `json:"output_tokens"`
	MaxTokens        int `json:"max_tokens"`
	Tokens           int `json:"maxTokens"`
}

func positive(values ...int) int {
	for _, n := range values {
		if n > 0 {
			return n
		}
	}
	return 0
}

func (l *tokenLimits) apply(m *Model) {
	if m.Context == 0 {
		m.Context = positive(l.MaxModelLen, l.ContextLength, l.ContextWindow, l.MaxContextWindow, l.MaxInput, l.MaxContext,
			l.MaxTotal, l.MaxInputLength, l.MaxSequence, l.SequenceLength, l.MaxContextTokens, l.InputLimit, l.GoogleInput,
			l.Context, l.Window, l.Input, l.Ctx, l.CtxTrain, l.MaxPositions)
	}
	if m.Output == 0 {
		m.Output = positive(l.MaxOutput, l.MaxOutputTokens, l.MaxCompletion, l.MaxOutputLength, l.MaxNew,
			l.OutputLimit, l.GoogleOutput, l.Output, l.OutputTokens, l.MaxTokens, l.Tokens)
	}
}

// can is a list of words or an object of flags. Keep nested objects: some
// providers describe a feature's levels as well as whether it is supported.
type can map[string]any

func (c *can) UnmarshalJSON(data []byte) error {
	var value any
	if json.Unmarshal(data, &value) != nil {
		return nil
	}
	switch v := value.(type) {
	case []any:
		*c = make(can, len(v))
		for _, entry := range v {
			if word, ok := entry.(string); ok {
				(*c)[strings.ToLower(word)] = true
			}
		}
	case map[string]any:
		*c = v
		for word, entry := range v {
			if lower := strings.ToLower(word); lower != word {
				delete(v, word)
				v[lower] = entry
			}
		}
	}
	return nil
}

// An unexpected value is neither a yes nor a no. Anthropic wraps the flag
// inside {"supported": ...}.
func flag(values ...any) (yes, known bool) {
	for _, value := range values {
		if obj, ok := value.(map[string]any); ok {
			value = obj["supported"]
		}
		if v, ok := value.(bool); ok {
			return v, true
		}
	}
	return false, false
}

func (m *Model) setVision(value any) {
	if yes, known := flag(value); known {
		m.Vision, m.VisionKnown = yes, true
	}
}

type details struct {
	tokenLimits
	Limit           *tokenLimits `json:"limit"`
	Limits          *tokenLimits `json:"limits"`
	TopProvider     *tokenLimits `json:"top_provider"`
	Capabilities    can          `json:"capabilities"`
	Labels          []string     `json:"labels"`
	Parameters      []string     `json:"supported_parameters"`
	InputTypes      []string     `json:"input_types"`
	InputModalities []string     `json:"input_modalities"`
	Architecture    struct {
		Input []string `json:"input_modalities"`
	} `json:"architecture"`
	Vision                  any    `json:"vision"`
	SupportsVision          any    `json:"supports_vision"`
	ImageInput              any    `json:"image_input"`
	Tools                   any    `json:"tools"`
	ToolUse                 any    `json:"tool_use"`
	FunctionCalling         any    `json:"function_calling"`
	SupportsToolCalls       any    `json:"supports_tool_calls"`
	ToolCalling             any    `json:"tool_calling"`
	SupportsTools           any    `json:"supports_tools"`
	SupportsToolCalling     any    `json:"supports_tool_calling"`
	SupportsFunctionCalling any    `json:"supports_function_calling"`
	Reasoning               any    `json:"reasoning"`
	Thinking                any    `json:"thinking"`
	SupportsReasoning       any    `json:"supports_reasoning"`
	SupportsThinking        any    `json:"supports_thinking"`
	Levels                  []any  `json:"supported_reasoning_levels"`
	DefaultLevel            string `json:"default_reasoning_level"`
	SupportedEfforts        []any  `json:"supported_reasoning_efforts"`
	Efforts                 []any  `json:"reasoning_efforts"`
	DefaultEffort           string `json:"default_reasoning_effort"`
	Required                bool   `json:"reasoning_required"`
}

func mentions(words []string, names ...string) bool {
	for _, word := range words {
		if slices.Contains(names, strings.ToLower(word)) {
			return true
		}
	}
	return false
}

func (d *details) apply(m *Model) {
	for _, l := range []*tokenLimits{&d.tokenLimits, d.Limits, d.Limit, d.TopProvider} {
		if l != nil {
			l.apply(m)
		}
	}
	c := d.Capabilities
	if !m.VisionKnown && !m.Vision {
		m.Vision, m.VisionKnown = flag(d.Vision, d.SupportsVision, d.ImageInput, c["vision"], c["image_input"], c["supports_vision"])
		if !m.VisionKnown {
			m.Vision = mentions(d.Labels, "vision", "vlm")
			for _, inputs := range [][]string{d.InputTypes, d.InputModalities, d.Architecture.Input} {
				m.Vision = m.Vision || mentions(inputs, "image", "images", "vision")
				// A malformed modality should not turn a missing image into a no.
				if mentions(inputs, "text") && !slices.Contains(inputs, "") {
					m.VisionKnown = true
				}
			}
			m.VisionKnown = m.VisionKnown || m.Vision
		}
	}
	if m.ToolSupport == nil {
		yes, known := flag(d.Tools, d.SupportsTools, d.ToolCalling, d.SupportsToolCalling, d.SupportsToolCalls, d.ToolUse, d.FunctionCalling, d.SupportsFunctionCalling,
			c["tools"], c["tool_use"], c["tool_calls"], c["tool_calling"], c["tool-calling"], c["function_calling"],
			c["function_call"], c["trained_for_tool_use"], c["supports_tools"], c["supports_tool_calling"])
		if known {
			m.ToolSupport = new(yes)
		} else if mentions(d.Labels, "tools", "tool-calling", "tool_calling", "tool_use") || mentions(d.Parameters, "tools", "tool_choice", "functions", "function_call") {
			m.ToolSupport = new(true)
		}
	}
	if m.Reasoning == nil {
		m.Reasoning = d.reasoning()
	}
}

func canonicalEffort(value any) string {
	s, _ := value.(string)
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return s
	case "off":
		return "none"
	}
	return ""
}

// Codex uses both strings and objects containing an effort and a description.
func efforts(lists ...any) []string {
	for _, value := range lists {
		list, _ := value.([]any)
		var levels []string
		for _, item := range list {
			level := canonicalEffort(item)
			if obj, ok := item.(map[string]any); ok {
				level = first(canonicalEffort(obj["effort"]), canonicalEffort(obj["level"]), canonicalEffort(obj["reasoning_effort"]), canonicalEffort(obj["value"]))
			}
			if level != "" && !slices.Contains(levels, level) {
				levels = append(levels, level)
			}
		}
		if len(levels) > 0 {
			return levels
		}
	}
	return nil
}

func (d *details) reasoning() *Reasoning {
	c := d.Capabilities
	supported, known := flag(d.Reasoning, d.SupportsReasoning, d.Thinking, d.SupportsThinking,
		c["reasoning"], c["thinking"], c["supports_reasoning"], c["supports_thinking"], c["reasoning_effort"])
	if known && !supported {
		return &Reasoning{}
	}
	r := Reasoning{Required: d.Required}
	// Anthropic lists each control separately, including those it rejects.
	if effort, ok := c["effort"].(map[string]any); ok {
		if yes, _ := flag(effort); yes {
			supported = true
			for _, tier := range []string{"low", "medium", "high", "xhigh", "max"} {
				if yes, _ := flag(effort[tier]); yes {
					r.Efforts = append(r.Efforts, tier)
				}
			}
		}
	}
	if thinking, ok := c["thinking"].(map[string]any); ok {
		types, _ := thinking["types"].(map[string]any)
		adaptive, _ := flag(types["adaptive"])
		budgets, told := flag(types["enabled"])
		r.AdaptiveOnly = adaptive && told && !budgets
		if off, told := flag(types["disabled"]); told {
			r.Required = r.Required || !off
			if off && len(r.Efforts) > 0 {
				r.Efforts = slices.Insert(r.Efforts, 0, "none")
			}
		}
	}
	for _, source := range []any{d.Reasoning, c["reasoning"], d.Thinking, c["thinking"]} {
		if obj, ok := source.(map[string]any); ok {
			if len(r.Efforts) == 0 {
				r.Efforts = efforts(obj["supported_efforts"], obj["efforts"], obj["supported_reasoning_levels"], obj["allowed_options"])
				// LM Studio can advertise just an on/off switch rather than levels.
				if options, ok := obj["allowed_options"].([]any); ok && slices.Contains(options, any("on")) {
					supported = true
					if len(r.Efforts) == 1 && r.Efforts[0] == "none" {
						r.Efforts = nil
					}
				}
			}
			r.Default = first(r.Default, canonicalEffort(obj["default_effort"]), canonicalEffort(obj["default"]))
			mandatory, _ := flag(obj["mandatory"], obj["required"])
			r.Required = r.Required || mandatory
		}
	}
	if len(r.Efforts) == 0 {
		r.Efforts = efforts(d.Levels, d.SupportedEfforts, d.Efforts, c["supported_reasoning_levels"], c["reasoning_efforts"])
	}
	r.Default = first(r.Default, canonicalEffort(d.DefaultLevel), canonicalEffort(d.DefaultEffort))
	if !supported && !r.Required && len(r.Efforts) == 0 && r.Default == "" && !mentions(d.Labels, "reasoning", "thinking") && !mentions(d.Parameters, "reasoning", "reasoning_effort", "include_reasoning") {
		return nil
	}
	r.Supported = true
	if r.Required {
		r.Efforts = slices.DeleteFunc(r.Efforts, func(v string) bool { return v == "none" })
	}
	if r.Required && r.Default == "none" || len(r.Efforts) > 0 && !slices.Contains(r.Efforts, r.Default) {
		r.Default = ""
	}
	return new(r)
}

// /api/show describes the model on disk. /api/ps knows the context actually
// allocated to it, which can be much smaller and takes precedence.
type ollamaInfo struct {
	context      int
	capabilities []string
}

func ollamaShow(ctx context.Context, s *Server, id string) (ollamaInfo, bool) {
	body, _ := json.Marshal(struct {
		Model string `json:"model"`
	}{id})
	res, err := post(ctx, client, *s, "/api/show", body)
	if err != nil {
		return ollamaInfo{}, false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ollamaInfo{}, false
	}
	var show struct {
		Capabilities []string                   `json:"capabilities"`
		Info         map[string]json.RawMessage `json:"model_info"`
	}
	r := reply{status: res.StatusCode}
	r.body, _ = io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if !r.listed(&show) {
		return ollamaInfo{}, false
	}
	var arch string
	json.Unmarshal(show.Info["general.architecture"], &arch)
	var info ollamaInfo
	info.capabilities = show.Capabilities
	if arch != "" {
		json.Unmarshal(show.Info[arch+".context_length"], &info.context)
	} else {
		for key, raw := range show.Info {
			if strings.HasSuffix(key, ".context_length") {
				var n int
				if json.Unmarshal(raw, &n) == nil {
					info.context = max(info.context, n)
				}
			}
		}
	}
	return info, info.context > 0 || len(info.capabilities) != 0
}

func (o ollamaInfo) apply(m *Model) {
	m.Context = positive(m.Context, o.context)
	// Current Ollama gives the complete list. Older versions may give none.
	all := mentions(o.capabilities, "completion", "embedding") && !slices.Contains(o.capabilities, "")
	if vision := mentions(o.capabilities, "vision"); !m.VisionKnown && !m.Vision && (all || vision) {
		m.setVision(vision)
	}
	if tools := mentions(o.capabilities, "tools"); m.ToolSupport == nil && (all || tools) {
		m.ToolSupport = &tools
	}
	if thinking := mentions(o.capabilities, "thinking"); m.Reasoning == nil && (all || thinking) {
		m.Reasoning = &Reasoning{Supported: thinking}
	}
	if mentions(o.capabilities, "embedding") {
		m.Kind = "embedding"
	}
}

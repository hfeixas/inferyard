package gateway

import (
	"slices"
	"strings"

	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/translate"
)

// listing is the public name a client can ask for, not necessarily the name on
// the engine. Only the capability fields travel to the Clients page.
type listing struct {
	ID     string `json:"id"`
	Owner  string `json:"-"`
	Kind   string `json:"-"`
	Loaded bool   `json:"-"`
	capabilities
}

func either(a, b *bool) *bool {
	if a != nil && *a {
		return a
	}
	if b != nil && *b {
		return b
	}
	if a == nil {
		return nil
	}
	return b
}

// An effort, image or tool request can use any compatible server behind a
// name. Context and output are conservative across replicas and fallbacks;
// Auto, unlike a fixed name, selects by prompt length and answer size too.
func (l *listing) include(b backend, auto bool) {
	m := b.model
	c := capabilitiesOf(m)
	l.Loaded = l.Loaded || m.Loaded
	if l.Kind == "" {
		l.Kind, l.capabilities = m.Kind, c
		return
	}
	limit := func(a, b int) int {
		if auto || a == 0 || b == 0 {
			return max(a, b)
		}
		return min(a, b)
	}
	l.Context, l.Output = limit(l.Context, c.Context), limit(l.Output, c.Output)
	if l.Context > 0 && l.Output > l.Context {
		l.Output = l.Context
	}
	l.Vision = either(l.Vision, c.Vision)
	l.ToolSupport = either(l.ToolSupport, c.ToolSupport)
	a, r := l.Reasoning, c.Reasoning
	switch {
	case a == nil || r == nil:
		if r != nil && r.Supported {
			l.Reasoning = r
		} else if a != nil && !a.Supported {
			l.Reasoning = nil
		}
	case a.Supported || r.Supported:
		merged := &detect.Reasoning{Supported: true, Required: a.Required && r.Required}
		if a.Default == r.Default {
			merged.Default = a.Default
		}
		merged.Efforts = slices.Clone(a.Efforts)
		for _, e := range r.Efforts {
			if !slices.Contains(merged.Efforts, e) {
				merged.Efforts = append(merged.Efforts, e)
			}
		}
		if (!a.Supported || !r.Supported) && !slices.Contains(merged.Efforts, "none") && len(merged.Efforts) > 0 {
			merged.Efforts = append(merged.Efforts, "none")
		}
		l.Reasoning = merged
	}
}

func (g *Gateway) list(client Key) []listing {
	all := g.fleet.backends()
	list := make([]listing, 0, len(all)+1)
	seen := map[string]int{}
	add := func(l listing) {
		if l.Kind == "" || !client.may(l.ID, nil) {
			return
		}
		seen[l.ID] = len(list)
		list = append(list, l)
	}
	auto := listing{ID: Auto, Owner: "inferyard"}
	chosen := g.store.Auto()
	for _, b := range all {
		if b.model.Kind != "chat" {
			continue
		}
		if b.cloud() {
			chosenCloud := false
			for _, targets := range chosen {
				if b.rank(targets) >= 0 {
					chosenCloud = true
					break
				}
			}
			if !chosenCloud {
				continue
			}
		}
		auto.include(b, true)
	}
	add(auto)
	for _, a := range g.store.Aliases() {
		if strings.HasSuffix(a.Name, "*") {
			continue
		}
		l := listing{ID: a.Name, Owner: "inferyard"}
		for _, target := range a.Targets {
			servers, _ := g.fleet.answering(all, target, func() need { return need{kind: "chat"} })
			for _, b := range servers {
				l.include(b, false)
			}
		}
		add(l)
	}
	named := len(list)
	for _, b := range all {
		if index, found := seen[b.model.ID]; found {
			if index >= named {
				list[index].include(b, false)
			}
			continue
		}
		l := listing{ID: b.model.ID, Owner: b.server.Engine}
		l.include(b, false)
		add(l)
	}
	return list
}

// The common OpenAI-compatible discovery fields are also understood by
// clients that use the Responses and Anthropic APIs for inference.
func (l listing) public() map[string]any {
	m := map[string]any{"id": l.ID, "object": "model", "type": "model", "display_name": l.ID, "created": 1700000000, "created_at": "2023-11-14T22:13:20Z", "owned_by": l.Owner}
	if l.Context > 0 {
		m["context_length"], m["max_model_len"], m["context_window"] = l.Context, l.Context, l.Context
		m["max_input_tokens"] = l.Context
	}
	if l.Output > 0 {
		m["max_output_tokens"] = l.Output
		m["max_tokens"] = l.Output
	}
	if l.Kind != "chat" {
		m["reasoning"] = false
		m["output_modalities"] = []string{l.Kind}
		return m
	}
	if l.Vision != nil {
		input := []string{"text"}
		if *l.Vision {
			input = append(input, "image")
		}
		m["input_modalities"] = input
	}
	if l.ToolSupport != nil {
		m["supports_tools"] = *l.ToolSupport
	}
	if r := l.Reasoning; r != nil {
		m["reasoning"] = r.Supported
		if r.Supported {
			m["reasoning_required"] = r.Required
		}
		if r.Supported && len(r.Efforts) > 0 {
			type level struct {
				Effort string `json:"effort"`
			}
			levels := make([]level, len(r.Efforts))
			for i, effort := range r.Efforts {
				levels[i].Effort = effort
			}
			m["supported_reasoning_levels"] = levels
			if l.ID != Auto {
				var aliases map[string]string
				for _, tier := range []string{"minimal", "low", "medium", "high", "xhigh", "max"} {
					if served := closest(r, translate.Effort{Level: tier}).Level; tier != served {
						if aliases == nil {
							aliases = make(map[string]string)
						}
						aliases[tier] = served
					}
				}
				if aliases != nil {
					m["reasoning_effort_map"] = aliases
				}
			}
			if r.Default != "" {
				m["default_reasoning_level"] = r.Default
			}
		}
	}
	return m
}

func (l listing) ollamaThinking() map[string]any {
	r := l.Reasoning
	if !r.Supported {
		return map[string]any{"values": []bool{false}, "default": false}
	}
	var values []any
	if !r.Required && (len(r.Efforts) == 0 || slices.Contains(r.Efforts, "none")) {
		values = append(values, false)
	}
	if len(r.Efforts) == 0 {
		values = append(values, true)
	}
	for _, level := range r.Efforts {
		if level != "none" {
			values = append(values, level)
		}
	}
	out := map[string]any{"values": values}
	if r.Default == "none" {
		out["default"] = false
	} else if r.Default != "" {
		out["default"] = r.Default
	}
	return out
}

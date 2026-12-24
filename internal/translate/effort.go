package translate

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// Effort keeps the client's level or mode, and any explicit thinking token budget.
// An absent control is different from a request not to think.
type Effort struct {
	Level    string
	Budget   int
	adaptive bool // adaptive thinking can be paired with an explicit output_config.effort
}

// EffortRank orders canonical levels only. An unknown level isn't a request for none.
func EffortRank(tier string) int {
	for rank, level := range [...]string{"none", "minimal", "low", "medium", "high", "xhigh", "max"} {
		if tier == level {
			return rank
		}
	}
	return -1
}

// Tier is the comparable level for routing and APIs without token budgets.
func (e Effort) Tier() string {
	if EffortRank(e.Level) >= 0 {
		return e.Level
	}
	if e.Budget >= 8000 {
		return "high"
	}
	if e.Budget > 0 && e.Budget <= 2048 {
		return "low"
	}
	if e.Budget > 0 || e.Level == "enabled" || e.Level == "adaptive" || e.Level == "auto" {
		return "medium"
	}
	return ""
}

// WithTier retains a precise budget or mode only when it still describes the chosen tier.
func (e Effort) WithTier(tier string) Effort {
	if tier == e.Tier() {
		return e
	}
	return Effort{Level: tier}
}

// String is for the request log. Never copy arbitrary client strings into it.
func (e Effort) String() string {
	level := e.Level
	if EffortRank(level) < 0 && level != "enabled" && level != "adaptive" && level != "auto" {
		level = ""
	}
	if e.Budget > 0 && level != "none" {
		return first(level, "budget") + ":" + strconv.Itoa(e.Budget)
	}
	return level
}

// Translators have already decoded the whole request. The gateway needs only
// these controls, not another copy of the conversation and tool definitions.
var effortFields = [...]string{
	"reasoning_effort", "reasoningEffort", "reasoning", "thinking", "output_config", "think", "enable_thinking", "chat_template_kwargs", "extra_body",
	"thinkingBudget", "thinking_budget", "thinkingLevel", "thinking_level", "thinkingConfig", "thinking_config", "generationConfig", "generation_config",
}

func controls(top map[string]json.RawMessage) obj {
	var in obj
	for _, key := range effortFields {
		if raw := top[key]; raw != nil {
			var value any
			d := json.NewDecoder(bytes.NewReader(raw))
			d.UseNumber()
			if d.Decode(&value) == nil {
				if in == nil {
					in = obj{}
				}
				in[key] = value
			}
		}
	}
	return in
}

// ReadEffort reads reasoning controls regardless of the harness's API dialect.
func ReadEffort(top map[string]json.RawMessage) Effort {
	e, _ := parseEffort(controls(top), "")
	return e
}

// NeedsEffortConversion distinguishes foreign or conflicting controls from
// native ones that a same-API proxy should pass through untouched.
func NeedsEffortConversion(top map[string]json.RawMessage, api string) bool {
	_, convert := parseEffort(controls(top), api)
	return convert
}

func parseEffort(in obj, api string) (e Effort, convert bool) {
	if in == nil {
		return
	}
	// Explicit off wins over any other control. Otherwise prefer an explicit
	// level to a budget and a budget to a generic request to think.
	add := func(level string, budget int, native bool) {
		if !native || (e.Level != "" && (level == "none") != (e.Level == "none")) {
			convert = true
		}
		if e.Level == "none" {
			return
		}
		if level == "none" {
			e = Effort{Level: "none"}
			return
		}
		if e.Level == "" || EffortRank(e.Level) < 0 && level != "enabled" {
			e.Level = level
		}
		if budget > 0 {
			e.Budget = budget
		}
		if level == "adaptive" {
			e.adaptive = true
		}
	}
	level := func(v any, native bool) {
		s := str(v)
		if len(s) > 8 {
			return
		}
		l := strings.ToLower(s)
		switch l {
		case "disabled", "off":
			add("none", 0, false)
		case "enabled", "adaptive", "auto":
			add(l, 0, false)
		default:
			if EffortRank(l) >= 0 {
				add(l, 0, native && l == s)
			}
		}
	}
	flag := func(v any, native bool) {
		switch v {
		case false:
			add("none", 0, native)
		case true:
			add("enabled", 0, native)
		}
	}
	budget := func(v any, native, dynamic bool) {
		n, ok := v.(json.Number)
		if !ok {
			return
		}
		count, err := strconv.Atoi(n.String())
		if err != nil {
			return
		}
		switch {
		case count > 0:
			add("enabled", count, native)
		case count == 0:
			add("none", 0, native)
		case count == -1 && dynamic:
			add("auto", 0, false)
		}
	}
	chat := api == "chat" || api == "completions"
	level(in["reasoning_effort"], chat)
	level(in["reasoningEffort"], false)
	r := asObj(in["reasoning"])
	level(r["effort"], api == "responses" || chat && (r["enabled"] != nil || r["max_tokens"] != nil))
	flag(r["enabled"], chat)
	budget(r["max_tokens"], chat, false)
	output := asObj(in["output_config"])["effort"]
	level(output, api == "messages" && output != "minimal" && output != "none")
	t := asObj(in["thinking"])
	switch t["type"] {
	case "disabled":
		add("none", 0, api == "messages")
	case "adaptive":
		add("adaptive", 0, api == "messages")
	case "enabled":
		add("enabled", 0, api == "messages")
		budget(t["budget_tokens"], api == "messages", false)
		budget(t["budgetTokens"], false, false)
	}
	kwargs := asObj(in["chat_template_kwargs"])
	level(kwargs["reasoning_effort"], chat)
	flag(kwargs["enable_thinking"], chat)
	flag(kwargs["thinking"], chat)
	flag(in["enable_thinking"], chat)
	flag(in["think"], false)
	level(in["think"], false)
	thinkingConfigs(in, func(cfg obj) {
		level(cfg["thinkingLevel"], false)
		level(cfg["thinking_level"], false)
		budget(cfg["thinkingBudget"], false, true)
		budget(cfg["thinking_budget"], false, true)
	})
	return
}

// Gemini clients send both JSON and SDK field names. Some Chat clients
// flatten either or both wrappers. Remove only wrappers emptied by a rewrite.
func thinkingConfigs(in obj, visit func(obj)) {
	walk := func(o obj, f func(obj), keys ...string) {
		f(o)
		for _, key := range keys {
			if child := asObj(o[key]); len(child) > 0 {
				f(child)
				if len(child) == 0 {
					delete(o, key)
				}
			}
		}
	}
	walk(in, func(gen obj) {
		walk(gen, visit, "thinkingConfig", "thinking_config")
	}, "generationConfig", "generation_config")
	// Google's OpenAI compatibility endpoint nests these settings in
	// extra_body.google. Preserve include_thoughts and unrelated options.
	if extra := asObj(in["extra_body"]); len(extra) > 0 {
		if google := asObj(extra["google"]); len(google) > 0 {
			walk(google, visit, "thinkingConfig", "thinking_config")
			if len(google) == 0 {
				delete(extra, "google")
			}
			if len(extra) == 0 {
				delete(in, "extra_body")
			}
		}
	}
}

// ApplyEffort replaces only reasoning controls. An empty Effort removes them.
func ApplyEffort(top map[string]json.RawMessage, api string, effort Effort) {
	out := controls(top)
	if out == nil {
		out = obj{}
	}
	delete(out, "reasoning_effort")
	delete(out, "reasoningEffort")
	thinking := asObj(out["thinking"])
	delete(out, "thinking")
	delete(out, "think")
	delete(out, "enable_thinking")
	remove := func(parent obj, key string, fields ...string) {
		o := asObj(parent[key])
		if len(o) == 0 {
			return
		}
		for _, name := range fields {
			delete(o, name)
		}
		if len(o) == 0 {
			delete(parent, key)
		}
	}
	remove(out, "reasoning", "effort", "enabled", "max_tokens")
	remove(out, "output_config", "effort")
	remove(out, "chat_template_kwargs", "enable_thinking", "thinking", "reasoning_effort")
	thinkingConfigs(out, func(cfg obj) {
		delete(cfg, "thinkingLevel")
		delete(cfg, "thinking_level")
		delete(cfg, "thinkingBudget")
		delete(cfg, "thinking_budget")
	})
	if api == "messages" && effort.Budget > 0 {
		var limit int
		json.Unmarshal(top["max_tokens"], &limit)
		out["max_tokens"] = limit
	}
	putEffort(out, api, effort)
	if next := asObj(out["thinking"]); next != nil && next["type"] != "disabled" {
		for _, k := range []string{"display", "block_binding"} {
			if v := thinking[k]; v != nil {
				next[k] = v
			}
		}
	}
	for _, name := range effortFields {
		if v, ok := out[name]; ok {
			top[name] = encode(v)
		} else {
			delete(top, name)
		}
	}
}

func translateEffort(in, out obj, api string) {
	e, _ := parseEffort(in, "")
	putEffort(out, api, e)
}

func putEffort(out obj, api string, e Effort) {
	tier := e.Tier()
	if tier == "" {
		return
	}
	set := func(key string) {
		o := asObj(out[key])
		if o == nil {
			o = obj{}
			out[key] = o
		}
		o["effort"] = tier
	}
	switch api {
	case "chat_template_kwargs":
		o := asObj(out["chat_template_kwargs"])
		if o == nil {
			o = obj{}
			out["chat_template_kwargs"] = o
		}
		o["enable_thinking"] = tier != "none"
		if tier != "none" {
			o["reasoning_effort"] = tier
		}
	case "enable_thinking":
		out["enable_thinking"] = tier != "none"
	case "google-budget":
		sub := func(parent obj, key string) obj {
			child := asObj(parent[key])
			if child == nil {
				child = obj{}
				parent[key] = child
			}
			return child
		}
		google := sub(sub(out, "extra_body"), "google")
		sub(google, "thinking_config")["thinking_budget"] = e.Budget
	case "adaptive":
		e = Effort{Level: tier, adaptive: true}
		fallthrough
	case "messages":
		if tier == "none" {
			out["thinking"] = obj{"type": "disabled"}
			return
		}
		// Manual thinking needs at least 1024 tokens, strictly less than
		// max_tokens. Never raise the caller's output limit to fit a budget.
		limit, _ := out["max_tokens"].(int)
		if e.Budget >= 1024 && (limit == 0 || e.Budget < limit) {
			out["thinking"] = obj{"type": "enabled", "budget_tokens": e.Budget}
			if EffortRank(e.Level) < 0 {
				return
			}
		} else if e.adaptive || EffortRank(e.Level) < 0 || e.Budget > 0 {
			out["thinking"] = obj{"type": "adaptive"}
			if e.Budget == 0 && EffortRank(e.Level) < 0 {
				return
			}
		}
		if tier == "minimal" {
			tier = "low"
		}
		set("output_config")
	case "openrouter":
		o := asObj(out["reasoning"])
		if o == nil {
			o = obj{}
			out["reasoning"] = o
		}
		switch {
		case EffortRank(e.Level) >= 0:
			o["effort"] = tier
		case e.Budget > 0:
			o["max_tokens"] = e.Budget
		default:
			o["enabled"] = true
		}
	case "responses":
		set("reasoning")
	default:
		out["reasoning_effort"] = tier
	}
}

package gateway

import (
	"encoding/json"
	"slices"

	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/translate"
)

// Auto doesn't silently change an explicit level. A mode or token budget,
// unlike a level, can be expressed using the closest tier the model offers.
func (b backend) accepts(e translate.Effort) bool {
	r := b.model.Reasoning
	if r == nil || e.Tier() == "" {
		return true
	}
	if e.Level == "none" {
		return !r.Required
	}
	return r.Supported && (len(r.Efforts) == 0 || translate.EffortRank(e.Level) < 0 || slices.Contains(r.Efforts, e.Level))
}

// A name can span deployments with different controls. Prefer exact matches
// even when a previous turn was on another server. Never turn thinking back
// on just because this request named a model instead of using Auto.
func compatible(order []backend, n need) []backend {
	if n.images || n.tools || n.effort.Level == "none" {
		order = slices.DeleteFunc(order, func(b backend) bool {
			return n.images && b.model.VisionKnown && !b.model.Vision ||
				n.tools && b.model.ToolSupport != nil && !*b.model.ToolSupport ||
				n.effort.Level == "none" && !b.accepts(n.effort)
		})
	}
	if len(order) > 1 && n.effort.Level != "" {
		slices.SortStableFunc(order, func(a, b backend) int {
			return bit(b.accepts(n.effort)) - bit(a.accepts(n.effort))
		})
	}
	return order
}

// For a specific model, stay at or below the requested effort if possible.
// Positive effort never rounds to off. The ordering of a provider's list is
// immaterial (some list max first, some last).
func closest(r *detect.Reasoning, e translate.Effort) translate.Effort {
	if r == nil || e.Tier() == "" {
		return e
	}
	if !r.Supported {
		return translate.Effort{}
	}
	if e.Level == "none" || len(r.Efforts) == 0 {
		return e
	}
	if e.Budget == 0 && translate.EffortRank(e.Level) < 0 && translate.EffortRank(r.Default) > 0 {
		return e.WithTier(r.Default)
	}
	want := translate.EffortRank(e.Tier())
	under, over := "", ""
	for _, level := range r.Efforts {
		n := translate.EffortRank(level)
		switch {
		case n == want:
			return e
		case n > 0 && n < want && n > translate.EffortRank(under):
			under = level
		case n > want && (over == "" || n < translate.EffortRank(over)):
			over = level
		}
	}
	if level := first(under, over); level != "" {
		return e.WithTier(level)
	}
	return e
}

// prepareEffort runs on the final API's fields. A native setting needs no
// rewrite unless it conflicts with another one or the deployment's controls.
func (a *attempt) prepareEffort(top map[string]json.RawMessage, asked translate.Effort) bool {
	if asked.Level == "" {
		return false
	}
	m, api := a.b.model, a.speaks
	e := closest(m.Reasoning, asked)
	chat := api == "chat" || api == "completions"
	changed := e.Tier() != asked.Tier() || a.native() && translate.NeedsEffortConversion(top, api)
	engine := a.b.server.Engine
	if chat && engine != "openrouter" {
		// OpenRouter's object and local chat templates aren't OpenAI controls.
		changed = changed || top["reasoning"] != nil && (asked.Budget > 0 || asked.Level == "enabled" || asked.Level == "none")
		if a.b.cloud() || engine == "tensorfold" {
			changed = changed || top["enable_thinking"] != nil || top["chat_template_kwargs"] != nil
		}
	}
	if !a.native() && api == "messages" && a.api == "responses" {
		// The intermediate Chat request could carry only the approximate tier.
		changed = changed || asked.Budget > 0 || translate.EffortRank(asked.Level) < 0
	}
	switch {
	case api == "messages" && m.Reasoning != nil && m.Reasoning.AdaptiveOnly && asked.Budget > 0:
		api, changed = "adaptive", true
	case chat && engine == "openrouter":
		api, changed = "openrouter", true
	case chat && engine == "gemini" && e.Budget > 0 && translate.EffortRank(e.Level) < 0:
		api, changed = "google-budget", true
	case chat && engine != "tensorfold" && e.Level != "":
		switch detect.ChatOff(m.ID) {
		case "chat_template_kwargs.enable_thinking":
			api, changed = "chat_template_kwargs", true
		case "enable_thinking":
			if e.Level == "none" {
				api, changed = "enable_thinking", true
			}
		}
	}
	if changed {
		translate.ApplyEffort(top, api, e)
	}
	a.sentEffort = translate.ReadEffort(top).String()
	switch {
	case e.Level == "":
		a.effortNote = "This model doesn't reason."
	case e.Tier() != asked.Tier():
		a.effortNote = "Adjusted to a level this model supports."
	case a.sentEffort != asked.String():
		a.effortNote = "Translated to the server's reasoning controls."
	}
	return changed
}

func effortField(field string) bool {
	switch field {
	case "reasoning", "reasoning_effort", "reasoning.effort", "reasoning.enabled", "reasoning.max_tokens", "thinking", "thinking.budget_tokens", "output_config.effort", "enable_thinking", "chat_template_kwargs", "chat_template_kwargs.enable_thinking", "chat_template_kwargs.reasoning_effort":
		return true
	}
	return false
}

// A successful retry can have different controls from the original attempt,
// including when a refusal was learned on a previous request.
func (a *attempt) afterTrim(body []byte) {
	if a.sentEffort == "" || !slices.ContainsFunc(a.left, effortField) {
		return
	}
	var top map[string]json.RawMessage
	json.Unmarshal(body, &top)
	if final := translate.ReadEffort(top).String(); final != a.sentEffort {
		a.sentEffort, a.effortNote = final, "The server refused the reasoning setting."
	}
}

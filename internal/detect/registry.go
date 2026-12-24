package detect

import "strings"

// Enrich fills gaps in a model listing, never replacing what the server told us.
// A deployment's limits can be much lower than the model's. Even a partial
// reasoning descriptor belongs to that server: don't splice in other levels.
func Enrich(m Model) Model {
	if m.Kind != "" && m.Kind != "chat" {
		return m
	}
	limits := func(context, output int, vision, tools bool) {
		if m.Context == 0 {
			m.Context = context
		}
		if m.Output == 0 {
			m.Output = output
		}
		if !m.VisionKnown {
			m.Vision = m.Vision || vision
			m.VisionKnown = true
		}
		if m.ToolSupport == nil {
			m.ToolSupport = new(tools)
		}
	}
	// List only distinct settings, in order, with none first if available.
	// No list means reasoning is native but its controls aren't established.
	thinking := func(def string, levels ...string) {
		if m.Reasoning == nil {
			m.Reasoning = &Reasoning{Supported: true, Default: def, Efforts: levels, Required: len(levels) != 0 && levels[0] != "none"}
		}
	}
	plain := func() {
		if m.Reasoning == nil {
			m.Reasoning = &Reasoning{}
		}
	}

	switch registryID(m.ID) {
	// Foundry deployment cards (https://ai.azure.com/catalog/models/<ID>),
	// https://fireworks.ai/models and https://docs.fireworks.ai/api-reference/post-chatcompletions.
	// FW- is a hosting distinction, not a prefix to strip. In particular the
	// DeepSeek API's output ceiling is not published on the Fireworks card.
	case "fw-deepseek-v4.1-flash", "fw-deepseek-v4.1-flash-1017", "fw-deepseek-v4.1-flash-1214",
		"accounts/fireworks/models/deepseek-v4p1-flash", "accounts/fireworks/models/deepseek-v4p1-flash-1017", "accounts/fireworks/models/deepseek-v4p1-flash-1214":
		limits(1_048_576, 0, true, true)
		thinking("high", "none", "low", "high", "max")
	case "fw-glm-5.3", "accounts/fireworks/models/glm-5p3":
		limits(1_048_576, 131_072, false, true)
		thinking("", "low", "high", "max")
	case "fw-glm-5.3-flash", "accounts/fireworks/models/glm-5p3-flash":
		limits(1_048_576, 0, true, true)
		thinking("")
	case "fw-qwen4-max":
		// The Foundry card specifies 262,144, not Alibaba's context or controls.
		limits(262_144, 0, true, true)
		thinking("")
	case "fw-kimi-k3", "accounts/fireworks/models/kimi-k3":
		limits(1_048_576, 0, true, true)
		thinking("max", "none", "low", "high", "max")
	case "fw-kimi-k3.1-pro", "accounts/fireworks/models/kimi-k3p1-pro":
		limits(1_048_576, 0, true, true)
		thinking("")

	// https://api-docs.deepseek.com/api/list-models.md and /quick_start/pricing
	// identify deepseek-flash as 1214. The older unprefixed Foundry listings
	// below advertise text input only, despite the underlying vision encoder.
	case "deepseek-flash", "deepseek-v4.1-flash-1214", "deepseek-v41-flash-1214-official", "deepseek-ai/deepseek-v4.1-flash-1214":
		limits(1_048_576, 393_216, true, true)
		thinking("high", "none", "low", "high", "max")
	case "deepseek/deepseek-v4.1-flash-20261214":
		// OpenRouter's /endpoints lists different output ceilings by host.
		limits(1_048_576, 0, true, true)
		thinking("")
	case "deepseek-v4.1-flash", "deepseek-v4.1-flash-1017", "deepseek-v4-pro":
		limits(1_000_000, 128_000, false, true)
		thinking("")

	// https://docs.z.ai/guides/llm/glm-5.3 and huggingface.co/zai-org/GLM-5.3-Flash
	case "glm-5.3", "zai-org/glm-5.3", "z-ai/glm-5.3":
		limits(1_048_576, 131_072, false, true)
		thinking("max", "low", "high", "max")
	case "glm-5.3-flash", "zai-org/glm-5.3-flash", "z-ai/glm-5.3-flash":
		limits(1_048_576, 0, true, true)
		thinking("max", "low", "high", "max")
	// https://www.alibabacloud.com/help/en/model-studio/qwen4-max and
	// https://huggingface.co/Qwen/Qwen4-35B-A3B (off = enable_thinking:false).
	case "qwen4-max", "qwen/qwen4-max":
		limits(1_000_000, 0, true, true)
		thinking("high", "none", "low", "high", "xhigh")
	case "qwen4-35b-a3b", "qwen/qwen4-35b-a3b", "qwen4-35b-a3b-4bit", "mlx-community/qwen4-35b-a3b-4bit":
		limits(1_048_576, 0, true, true)
		thinking("high", "none", "low", "high", "xhigh")
	// https://docs.mistral.ai/inference/conversations/reasoning (GA, not Preview)
	// and huggingface.co/mistralai/Mistral-Large-4-1T-A52B/blob/main/config.json.
	case "mistral-large-4-latest", "mistral-large-4", "mistral-large-4-0", "mistralai/mistral-large-4-0", "mistralai/mistral-large-4-1t-a52b":
		limits(1_048_576, 0, true, true)
		thinking("high", "low", "medium", "high")
	case "mistral-large-3":
		limits(128_000, 4096, true, true)
		plain()

	// https://learn.microsoft.com/azure/foundry/foundry-models/concepts/models-sold-directly-by-azure
	// and the per-deployment cards above. Where direct hosting differs, use
	// the narrower Foundry limits for thin listings with an ambiguous ID.
	// https://platform.kimi.ai/docs/guide/use-thinking-models — unlike
	// Fireworks' K3 implementation, Moonshot doesn't accept disabled thinking.
	case "kimi-k3.1-pro":
		limits(1_000_000, 262_144, true, true)
		thinking("max", "low", "high", "max")
	case "kimi-k3":
		limits(1_000_000, 0, true, true)
		thinking("max", "low", "high", "max")
	case "kimi-k2.7-code", "kimi-k2.6", "kimi-k2.5":
		limits(262_144, 262_144, true, true)
		thinking("")
	// https://learn.microsoft.com/azure/foundry/foundry-models/concepts/models-from-partners
	case "phi-4":
		limits(16_384, 16_384, false, false)
		plain()
	case "llama-3.3-70b-instruct":
		limits(128_000, 8192, false, false)
		plain()
	// https://docs.grok.com/developers/models/grok-4.7 and /grok-4.6
	case "grok-4.7", "grok-4.7-latest", "x-ai/grok-4.7":
		limits(500_000, 500_000, true, true)
		thinking("high", "low", "medium", "high", "xhigh")
	case "grok-4.6":
		limits(200_000, 128_000, true, true)
		thinking("high", "low", "medium", "high", "xhigh")
	case "grok-4.6-latest", "x-ai/grok-4.6":
		limits(500_000, 0, true, true)
		thinking("high", "low", "medium", "high", "xhigh")

	// https://platform.claude.com/docs/en/models/overview and
	// /build-with-claude/thinking/reference/configuration. These Messages
	// models take adaptive thinking, not the older explicit token budget.
	case "claude-fable-5-2", "claude-opus-5-6", "claude-sonnet-5-6", "claude-haiku-5-5":
		limits(1_000_000, 128_000, true, true)
		if m.Reasoning == nil {
			switch registryID(m.ID) {
			case "claude-haiku-5-5":
				thinking("medium", "none", "low", "medium", "high", "xhigh", "max")
			case "claude-fable-5-2":
				thinking("high", "low", "medium", "high", "xhigh", "max")
			default:
				thinking("medium", "low", "medium", "high", "xhigh", "max")
			}
			m.Reasoning.AdaptiveOnly = true
		}
	// https://ai.google.dev/gemini-api/docs/thinking and /models/<ID>.
	// Use synchronous limits: this gateway doesn't run background jobs.
	case "gemini-4-neon", "gemini-4-hydrogen":
		limits(1_048_576, 65_536, true, true)
		thinking("high", "low", "medium", "high", "xhigh")
	case "gemini-helium":
		limits(1_048_576, 65_536, true, true)
		thinking("high", "minimal", "low", "medium", "high", "xhigh")
	case "gemini-4-carbon":
		limits(1_048_576, 32_768, true, true)
		thinking("medium", "low", "medium", "high")
	case "gemini-3.1-flash-lite":
		limits(1_048_576, 65_536, true, true)
		thinking("minimal", "minimal", "low", "medium", "high")
	case "gemini-3-flash-preview":
		limits(1_048_576, 65_536, true, true)
		thinking("high", "minimal", "low", "medium", "high")
	case "gemini-3.1-pro-preview":
		thinking("high", "low", "medium", "high")
	case "gemini-2.5-flash-lite":
		thinking("none", "none", "low", "medium", "high")

	// https://developers.openai.com/api/docs/models/<ID> and
	// https://developers.openai.com/api/docs/guides/deployment-checklist
	case "gpt-6.3-astra", "gpt-6.1-sol":
		limits(1_050_000, 128_000, true, true)
		thinking("medium", "low", "medium", "high", "xhigh", "max")
	case "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6-astra":
		limits(1_050_000, 128_000, true, true)
		thinking("", "low", "medium", "high", "xhigh", "max")
	case "gpt-6.1-terra", "gpt-6-luna", "gpt-6-sol":
		limits(1_050_000, 128_000, true, true)
		thinking("medium", "none", "low", "medium", "high", "xhigh", "max")
	case "gpt-5.5":
		limits(1_050_000, 128_000, true, true)
		thinking("medium", "none", "low", "medium", "high", "xhigh")
	case "gpt-5.4":
		limits(1_050_000, 128_000, true, true)
		thinking("none", "none", "low", "medium", "high", "xhigh")
	case "gpt-5.4-mini", "gpt-5.4-nano", "gpt-5.2":
		limits(400_000, 128_000, true, true)
		thinking("none", "none", "low", "medium", "high", "xhigh")
	case "gpt-5.3-codex":
		limits(400_000, 128_000, true, true)
		thinking("", "low", "medium", "high", "xhigh")
	case "gpt-oss-120b", "gpt-oss-20b":
		limits(131_072, 131_072, false, true)
		thinking("medium", "low", "medium", "high")
	case "gpt-4o-mini":
		limits(128_000, 16_384, true, true)
		plain()
	}
	return m
}

// ChatOff identifies a nonstandard switch for disabling Chat reasoning.
// See Alibaba's Qwen4-Max parameters and Qwen4-35B-A3B's serving example
// above. Don't assume Fireworks or an aggregator speaks the native dialect.
func ChatOff(id string) string {
	switch registryID(id) {
	case "qwen4-max":
		return "enable_thinking"
	case "qwen4-35b-a3b", "qwen/qwen4-35b-a3b", "qwen4-35b-a3b-4bit", "mlx-community/qwen4-35b-a3b-4bit":
		return "chat_template_kwargs.enable_thinking"
	}
	return ""
}

// ToolsNeedResponses reports models whose Chat API can't reliably call tools.
// GPT-6 Luna and Sol only allow it in Chat with reasoning explicitly disabled.
func ToolsNeedResponses(id string) bool {
	switch registryID(id) {
	case "gpt-6.3-astra", "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-astra", "gpt-6-sol", "gpt-6-luna", "gpt-5.3-codex":
		return true
	}
	return false
}

// Match only published snapshots. A path, arbitrary revision, or fine-tune
// ending in a familiar name isn't evidence of the same serving capabilities.
func registryID(id string) string {
	id = strings.ToLower(id)
	if strings.HasPrefix(id, "openai/gpt-") {
		id = id[len("openai/"):]
	}
	switch id {
	case "gpt-6.3-astra-2026-12-11", "gpt-6.2-astra-2026-11-17", "gpt-6.2-sol-2026-11-17", "gpt-6.1-sol-2026-09-29", "gpt-6.1-terra-2026-10-26",
		"gpt-6-astra-2026-09-03", "gpt-6-luna-2026-09-22", "gpt-6-sol-2026-09-22", "gpt-5.5-2026-04-24", "gpt-5.4-2026-03-05",
		"gpt-5.4-mini-2026-03-17", "gpt-5.4-nano-2026-03-17", "gpt-5.3-codex-2026-02-24", "gpt-5.2-2025-12-11", "gpt-4o-mini-2024-07-18":
		return id[:len(id)-len("-2006-01-02")]
	}
	return id
}

package gateway

import (
	"regexp"
	"strings"
)

// How a model was packed, not what it learned: these don't make it a different model.
var packing = regexp.MustCompile(`(?i)[-_.:@](?:ud-)?(?:i?q\d+(?:_[a-z0-9]+)*|oq\d+[a-z]*|\d+(?:\.\d+)?-?(?:bit|bpw)|w\d+a\d+|(?:nv|mx)?fp\d+|bf16|int\d+|nf4|gguf|mlx|awq|gptq|exl[23]|dwq|autoround|imatrix|official|latest)\b`)

var plain = regexp.MustCompile(`[^a-z0-9]+`)

// family is a model's identity as far as its name tells: the same for one set of weights under different names and
// quantisations, so that "a different model" means something. DeepSeek-V4.1-Flash-1214 and
// deepseek-v41-flash-1214-official are one; Qwen4-35B and Qwen4-8B are two.
func family(id string) string {
	name := strings.TrimSuffix(id[strings.LastIndexByte(id, '/')+1:], ".gguf")
	for {
		shorter := packing.ReplaceAllString(name, "")
		if shorter == name {
			break
		}
		name = shorter
	}
	if f := plain.ReplaceAllString(strings.ToLower(name), ""); f != "" {
		return f
	}
	return strings.ToLower(id)
}

package gateway

import "testing"

func TestFamily(t *testing.T) {
	for _, same := range [][]string{
		{"DeepSeek-V4.1-Flash-1214", "deepseek-v41-flash-1214-official", "deepseek-ai/DeepSeek-V4.1-Flash-1214", "DeepSeek-V4.1-Flash-1214-exl3-2.9bpw"},
		{"Qwen4-35B-A3B", "Qwen4-35B-A3B-4bit", "mlx-community/Qwen4-35B-A3B-oQ4e", "qwen4:35b-a3b-q4_K_M", "Qwen4-35B-A3B-UD-Q4_K_XL.gguf"},
		{"nomic-embed-text", "nomic-embed-text:latest"},
		{"Mistral-5-Nano", "Mistral-5-Nano-NVFP4", "Mistral-5-Nano.Q4_K_M"},
	} {
		for _, id := range same {
			if family(id) != family(same[0]) {
				t.Errorf("%s is %q, %s is %q", id, family(id), same[0], family(same[0]))
			}
		}
	}
	apart := []string{"Qwen4-35B-A3B", "Qwen4-8B", "Qwen3.8-Flash-Next", "DeepSeek-V4.1-Flash-1214", "DeepSeek-V4.1-Flash-1017", "DeepSeek-V4-Flash", "Qwen4-35B-A3B-Base", "4bit"}
	seen := map[string]string{}
	for _, id := range apart {
		if other := seen[family(id)]; other != "" {
			t.Errorf("%s and %s are both %q", id, other, family(id))
		}
		seen[family(id)] = id
	}
}

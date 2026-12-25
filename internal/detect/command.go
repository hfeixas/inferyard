package detect

import (
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ShellCommand quotes an already trusted argv for a POSIX shell. It does not redact anything.
func ShellCommand(args []string) string {
	var line strings.Builder
	for _, arg := range args {
		shellWord(&line, arg)
	}
	return line.String()
}

var plainWord = regexp.MustCompile(`^[a-zA-Z0-9_@%+=:,./-]+$`)

func shellWord(line *strings.Builder, arg string) {
	first := line.Len() == 0
	if !first {
		line.WriteByte(' ')
	}
	if plainWord.MatchString(arg) && !(first && strings.Contains(arg, "=")) {
		line.WriteString(arg)
		return
	}
	line.WriteByte('\'')
	line.WriteString(strings.ReplaceAll(arg, "'", `'\''`))
	line.WriteByte('\'')
}

// RunCommand shows only the part of the observed invocation we can account for.
// Never infer a program from API replies, nor resume after an unknown argument:
// ps on macOS flattens argv, so even a plausible next flag could be prompt text.
func (s Server) RunCommand() string {
	if !s.commandPath(s.exe) {
		return ""
	}
	name, args := strings.ToLower(filepath.Base(s.exe)), s.args
	if pythonName.MatchString(name) {
		for len(args) > 0 && (args[0] == "-u" || args[0] == "-B" || args[0] == "-O" || args[0] == "-I") {
			args = args[1:]
		}
		module := len(args) > 0 && args[0] == "-m"
		if module {
			args = args[1:]
		}
		if len(args) == 0 || !s.commandPath(args[0]) || module && strings.Contains(args[0], "/") {
			return ""
		}
		name, args = strings.TrimSuffix(filepath.Base(args[0]), ".py"), args[1:]
	}
	engine := commandEngine(name)
	if s.Engine == "tensorfold" && strings.HasPrefix(name, "tensorfold-") {
		engine = "tensorfold"
	}
	if engine == "" {
		return ""
	}
	if len(args) > 0 {
		switch args[0] {
		case "serve":
			args = args[1:]
			switch engine {
			case "vllm", "vllm-mlx", "aphrodite", "tensorfold", "max":
				if len(args) > 0 && s.commandModel(args[0]) {
					args = args[1:]
				}
			}
		case "server", "runner":
			args = args[1:]
		}
	}
	for len(args) > 0 {
		n := s.commandOption(args)
		if n == 0 {
			break
		}
		args = args[n:]
	}
	var line strings.Builder
	shellWord(&line, s.exe)
	for _, arg := range s.args[:len(s.args)-len(args)] {
		shellWord(&line, arg)
	}
	if len(args) > 0 {
		shellWord(&line, "[omitted]")
	}
	return line.String()
}

var pythonName = regexp.MustCompile(`^python(3(\.[0-9]{1,2}t?)?)?$`)

// Detection can match a word anywhere in a path. For display require an exact
// program name or a known Python entry point, not an arbitrary script or -c.
func commandEngine(name string) string {
	switch name {
	case "vllm.entrypoints.openai.api_server", "vllm.entrypoints.cli.main":
		return "vllm"
	case "omlx.cli", "omlx-cli":
		return "omlx"
	case "tensorfold-native":
		return "tensorfold"
	case "sglang.launch_server":
		return "sglang"
	case "mlx_lm.server", "mlx_vlm.server", "vllm_mlx.server":
		name = strings.TrimSuffix(name, ".server")
	case "max":
		return "max"
	}
	for _, e := range engines {
		if slices.Contains(e.words, name) {
			return e.id
		}
	}
	return ""
}

// Keep ordinary local paths and model IDs, not URLs, userinfo, query strings,
// environment assignments, control characters or recognizable access tokens.
var localName = regexp.MustCompile(`^[\pL\pN_./][\pL\pM\pN_./ +'()-]*$`)
var credential = regexp.MustCompile(`(?i)(^|[^a-z0-9])(hf_|sk-|ghp_|github_pat_|iy_|eyJ[A-Za-z0-9_-]+\.)`)

func (s Server) commandPath(value string) bool {
	return localName.MatchString(value) && !strings.Contains(value, "//") && !credential.MatchString(value) && (s.Key == "" || !strings.Contains(value, s.Key))
}

func (s Server) commandModel(value string) bool {
	if !s.commandPath(value) {
		return false
	}
	if strings.Contains(value, "/") || strings.HasSuffix(value, ".gguf") || strings.HasSuffix(value, ".safetensors") {
		return true
	}
	for _, m := range s.Models {
		if m.ID == value {
			return true
		}
	}
	return false
}

// commandOption returns the number of complete argv words safe to show.
func (s Server) commandOption(args []string) int {
	flag, value, joined := strings.Cut(args[0], "=")
	n := 1
	if !joined {
		switch flag {
		case "--metrics", "--mlock", "--no-mmap", "--no-warmup", "--no-webui", "--no-ui", "--offline", "--vision", "--no-update-check", "--embedding", "--embeddings", "--jinja", "--enforce-eager", "--enable-prefix-caching",
			"--headless", "--serve", "--no-plugins", "--language-only", "--no-hf-cache", "--no-cache":
			return 1
		case "-fa", "--flash-attn": // older llama-server uses it without a value
			if len(args) == 1 || strings.HasPrefix(args[1], "-") {
				return 1
			}
		}
		if len(args) < 2 {
			return 0
		}
		n, value = 2, args[1]
	}
	if value == "" || value == s.Key {
		return 0
	}
	switch flag {
	case "-m", "--model", "--model-id", "--model-path", "--models-dir", "--model-dir", "--draft-model", "--quantized-file", "--base-path", "--mmproj", "-hf", "--hf-repo":
		if s.commandModel(value) {
			return n
		}
	case "--alias", "-a", "--served-model-name", "--name":
		for _, m := range s.Models {
			if m.ID == value && s.commandPath(value) {
				return n
			}
		}
	case "--host":
		if addr, err := netip.ParseAddr(value); value == "localhost" || err == nil && addr.Zone() == "" {
			return n
		}
	case "--port":
		if _, err := strconv.ParseUint(value, 10, 16); err == nil {
			return n
		}
	case "--context", "--max-context", "--vision-max-images", "--vision-image-tokens", "--prompt-cache-gib",
		"-c", "--ctx-size", "-ngl", "--gpu-layers", "--n-gpu-layers", "--n_gpu_layers", "--n_ctx", "-t", "--threads", "--threads-batch", "-b", "--batch-size", "-ub", "--ubatch-size", "-np", "--parallel",
		"--max-model-len", "--max-num-seqs", "--max-num-batched-tokens", "--tensor-parallel-size", "-tp", "--pipeline-parallel-size", "-pp":
		if _, err := strconv.ParseInt(value, 10, 32); err == nil {
			return n
		}
	case "--gpu-memory-utilization", "--decode-share":
		if f, err := strconv.ParseFloat(value, 64); err == nil && f >= 0 && f <= 100 {
			return n
		}
	case "--backend":
		if value == "cuda" || value == "mlx" || value == "auto" {
			return n
		}
	case "--dtype":
		switch value {
		case "auto", "float", "float16", "float32", "half", "bfloat16":
			return n
		}
	case "-fa", "--flash-attn":
		if value == "auto" || value == "on" || value == "off" {
			return n
		}
	}
	return 0
}

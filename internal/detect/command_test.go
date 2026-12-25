package detect

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestShellCommand(t *testing.T) {
	args := []string{"/opt/Yard Bin/llama-server", "-m", "Sam's $(touch bad); *.gguf", "--port=8080", "", "$HOME"}
	want := `'/opt/Yard Bin/llama-server' -m 'Sam'\''s $(touch bad); *.gguf' --port=8080 '' '$HOME'`
	if got := ShellCommand(args); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := ShellCommand(nil); got != "" {
		t.Errorf("absent argv: %q", got)
	}
}

func TestRunCommandFromListener(t *testing.T) {
	l := fake(t, nil, http.StatusServiceUnavailable)
	l.Exe = "/opt/bin/llama-server"
	l.Args = []string{"-m", "/models/Pat's Model.gguf", "--host", "::1", "--port=8080", "-ngl", "-1", "-c", "8192", "--metrics", "--api-key", "hidden"}
	s, ok := Look(t.Context(), l, "")
	if !ok {
		t.Fatal("loading llama-server not detected")
	}
	want := `/opt/bin/llama-server -m '/models/Pat'\''s Model.gguf' --host ::1 --port=8080 -ngl -1 -c 8192 --metrics '[omitted]'`
	if got := s.RunCommand(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), l.Exe) || strings.Contains(string(b), "hidden") || strings.Contains(string(b), "Pat's") {
		t.Errorf("command in report: %s", b)
	}
}

func TestRunCommandEntryPoints(t *testing.T) {
	for _, line := range []string{
		"/Applications/Ollama.app/Contents/Resources/ollama serve",
		"ollama runner --model /home/me/.ollama/models/blobs/sha256-1234 --ctx-size 16384",
		"vllm serve Qwen/Qwen3-4B --dtype bfloat16 --tensor-parallel-size=2 --gpu-memory-utilization 0.85",
		"python3.12 -u -m vllm.entrypoints.openai.api_server --model=meta-llama/Llama-3 --host 0.0.0.0",
		"/venv/bin/python /venv/bin/vllm serve gpt2 --max-model-len 1024",
		"python -m mlx_lm server --model mlx-community/Qwen3-4B-4bit",
		"python3 -m llama_cpp.server --model ./some.gguf --n_gpu_layers 40",
		"python3 -m omlx.cli serve --headless --model-dir /weights --host 127.0.0.1 --port 8000",
		"splash serve --model local/qwen --model-dir /models/qwen.gguf --max-context 8192 --offline",
		"mlx-serve --serve --model /models/small --ctx-size 4096 --no-plugins",
		"tensorfold-native serve /models/small --backend cuda --port 8000",
		"mistralrs serve --quantized-file /models/small.gguf --port 8080",
		"inferd --model /models/qwen --port 8099",
		"python -m sglang.launch_server --model-path /models/example",
	} {
		argv := strings.Fields(line)
		s := Server{exe: argv[0], args: argv[1:], Models: []Model{{ID: "gpt2"}}}
		if got := s.RunCommand(); got != line {
			t.Errorf("got %q, want %q", got, line)
		}
	}
}

func TestRunCommandTensorFoldBuild(t *testing.T) {
	line := "tensorfold-dsv41 serve /models/small --name local --host 127.0.0.1 --port 8300 --context 8192 --parallel 4 --prompt-cache-gib 2 --vision --vision-max-images 4 --vision-image-tokens 512 --decode-share 0.5 --no-update-check"
	args := strings.Fields(line)
	s := Server{Engine: "tensorfold", exe: args[0], args: args[1:], Models: []Model{{ID: "local"}}}
	if got := s.RunCommand(); got != line {
		t.Errorf("got %q, want %q", got, line)
	}
}

func TestRunCommandUnavailable(t *testing.T) {
	for _, s := range []Server{
		{Engine: "vllm", Models: []Model{{ID: "model"}}, args: []string{"serve", "model"}},
		{exe: "https://user:pass@example.org/llama-server"},
		{exe: "env", args: []string{"TOKEN=hidden", "ollama", "serve"}},
		{exe: "/opt/llama-server/other"},
		{exe: "private-vllm"},
		{exe: "python3", args: []string{"-c", "import vllm"}},
		{exe: "python", args: []string{"-m", "vllm.private"}},
		{exe: "python", args: []string{"-m"}},
	} {
		if got := s.RunCommand(); got != "" {
			t.Errorf("unexpected command %q", got)
		}
	}
}

func TestRunCommandOmitsUntrustedTail(t *testing.T) {
	for _, args := range [][]string{
		{"--api-key=hidden"},
		{"--hf-token", "hidden"},
		{"--unknown", "/models/hidden.gguf"},
		{"--system-prompt", "some", "words", "--model", "/hidden/prompt.gguf"}, // ps lost the boundaries
		{"--", "--model", "org/hidden"},
		{"--model", "https://user:hidden@example.org/a.gguf"},
		{"--model=org/model?token=hidden"},
		{"-m", "/models/hf_hidden/file.gguf"},
		{"-m", "/models/saved-key/file.gguf"},
		{"-m", "/models/hidden\nother.gguf"},
		{"-m", "TOKEN=hidden"},
		{"--port", "hidden"},
		{"--host=::1%hidden"},
		{"--metrics=hidden"},
		{"--dtype=hidden"},
		{"--model"},
	} {
		s := Server{exe: "llama-server", args: args, Key: "saved-key"}
		if got := s.RunCommand(); got != "llama-server '[omitted]'" {
			t.Errorf("%q: got %q", args, got)
		}
	}
}

package market

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

var inferdBuild = Engine{
	ID: "inferd-v0.8.2-darwin-arm64-metal", Name: "inferd", Version: "v0.8.2",
	OS: "darwin", Arch: "arm64", Optimization: "Metal", Formats: []string{"GGUF"},
	Requirements: "macOS 27 only. Run inferd 0.8.2's ./install.sh with Python 3.12 to create ~/.venvs/inferd (or set INFERD_VENV). Single-file GGUF with tokenizer and chat template: Qwen3.5/3.6/3.8 dense 27B (loads as bf16) or Qwen4-35B-A3B.",
	URL:          "https://github.com/Incept5-AI/inferd/releases/download/v0.8.2/inferd-0.8.2-macos27-arm64.tar.gz",
	Size:         28703414,
	SHA256:       "ef66986d4a9df770ea3ffb9cf6e8627b8a2548ea116e55e2875bf4f3694823c7",
}

// Resolve the upstream virtualenv before the managed process gets its private HOME.
func inferdPython() string {
	venv := os.Getenv("INFERD_VENV")
	if venv == "" {
		home, _ := os.UserHomeDir()
		venv = filepath.Join(home, ".venvs", "inferd")
	}
	return filepath.Join(venv, "bin", "python")
}

func checkInferdPython(py, setup string) error {
	if info, err := os.Stat(py); !filepath.IsAbs(py) || err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return fmt.Errorf("inferd: missing executable %q; %s or set INFERD_VENV to the absolute path of its virtualenv", py, setup)
	}
	return nil
}

func preflightInferd(ctx context.Context, dir, model string) error {
	py := inferdPython()
	if err := checkInferdPython(py, "run inferd 0.8.2's ./install.sh with Python 3.12"); err != nil {
		return err
	}
	// Upstream refuses even newer major versions: the compiled Metal kernels
	// can give incorrect results when run on another macOS release.
	version, err := exec.Command("/usr/bin/sw_vers", "-productVersion").Output()
	if err != nil {
		return fmt.Errorf("inferd: checking macOS version: %w", err)
	}
	major, _, _ := strings.Cut(strings.TrimSpace(string(version)), ".")
	if major != "27" {
		return fmt.Errorf("inferd: these Metal kernels require macOS 27, found macOS %s", major)
	}
	// Use the pinned loader's metadata check before stopping the old model.
	check := exec.CommandContext(ctx, py, "-I", "-B", "frontend/gguf_view.py", "--facts", model)
	check.Dir = dir
	check.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	if err := check.Run(); err != nil {
		return fmt.Errorf("inferd: cannot read this GGUF (%w); choose a supported single-file Qwen3.5/3.6/3.8 dense 27B or Qwen4-35B-A3B quantization", err)
	}
	return nil
}

func installInferd(archive, dir string) error {
	if err := unpackBundle(archive, dir, "inferd-0.8.2/", "build/inferd"); err != nil {
		return err
	}
	return installInferdSupervisor(dir, inferdSupervisor, "build/core.metallib", "build/load_plan", "frontend/gguf_view.py",
		"frontend/serve.py", "frontend/profiles/__init__.py", "frontend/tokview.py", "frontend/structured.py")
}

func installInferdSupervisor(dir, supervisor string, files ...string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range files {
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("inferd: missing or invalid %s", name)
		}
	}
	return writeEngineFile(root, "serve.py", strings.NewReader(supervisor), 0600)
}

func inferdCommand(dir, model, alias string, port, context int) []string {
	return []string{inferdPython(), "-I", "-B", filepath.Join(dir, "serve.py"), "--model", model,
		"--name", alias, "--host", "127.0.0.1", "--port", strconv.Itoa(port), "--max-model-len", strconv.Itoa(context)}
}

// The native executable only speaks inferd's Unix socket protocol. Unlike
// upstream run.sh (nohup, pid files, stop-by-port), keep both it and the HTTP
// frontend in the agent's process group and stop when either child exits.
const inferdPreamble = `import argparse, json, os, signal, subprocess, sys, tempfile, time
from pathlib import Path

parser = argparse.ArgumentParser()
parser.add_argument('--model', required=True)
parser.add_argument('--max-model-len', required=True)
args, http = parser.parse_known_args()
os.chdir(Path(__file__).parent)
python = [sys.executable, '-I', '-B']
`

const inferdSupervisor = inferdPreamble + `
os.environ.update(INFERD_HOME=os.getcwd(), RESIDENCY='1', LOAD_CACHE='0')
view = subprocess.check_output(python + ['frontend/gguf_view.py', args.model, Path.home() / 'gguf'], text=True).strip()

# Mirror run.sh's dense-model memory guard. A quantized GGUF can expand to
# many times its on-disk size; don't silently requantize it to make it fit.
config = json.loads((Path(view) / 'config.json').read_text())
if config['model_type'] == 'qwen4_moe':
    if int(subprocess.check_output(['/usr/sbin/sysctl', '-n', 'hw.memsize'])) < 48 << 30:
        os.environ['GGUF_NATIVE'] = '1'
else:
    plan = subprocess.check_output(['build/load_plan', args.model, '--machine', 'this', '--agents', '1'], text=True, stderr=subprocess.STDOUT)
    for row in map(str.split, plan.splitlines()):
        if len(row) >= 7 and row[0] == 'bf16' and row[6] == 'NO':
            sys.exit(f'inferd: bf16 weights ({row[1]} GiB) exceed this Mac’s GPU budget')

# One running request, 1024 tokens per step, auto KV, one snapshot.
binary, frontend = 'build/inferd', 'frontend/serve.py'
native = ['1', '1024', '0', '1', args.max_model_len]
` + inferdWorkers

const inferdWorkers = `
signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
with tempfile.TemporaryDirectory(dir='.') as run:
    # Relative to the engine directory: Darwin's socket path limit is 103 bytes.
    sock = Path(Path(run).name) / 'engine.sock'
    engine = subprocess.Popen([binary, args.model, sock, *native])
    workers = [engine]
    try:
        while not sock.is_socket():
            if engine.poll() is not None:
                sys.exit(f'inferd exited before listening (status {engine.returncode})')
            time.sleep(0.1)
        workers.append(subprocess.Popen(python + [frontend, '--model', view, '--socket', sock,
                                                  '--max-model-len', args.max_model_len] + http))
        _, status = os.wait()
        sys.exit(os.waitstatus_to_exitcode(status))
    finally:
        for child in workers:
            if child.poll() is None:
                child.kill()
            child.wait()
`

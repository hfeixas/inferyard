package market

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

const sparkVenv = "Python 3.12 virtualenv with transformers 5, fastapi, uvicorn, jinja2 and pillow"

var inferdSparkBuild = Engine{
	ID: "inferd-v0.8.2-linux-arm64-spark-cuda13", Name: "inferd", Version: "v0.8.2",
	OS: "linux", Arch: "arm64", Optimization: "CUDA 13 (DGX Spark)", Formats: []string{"GGUF"},
	Requirements: "DGX Spark (GB10), DGX OS, NVIDIA driver 580+. Use a " + sparkVenv + " at ~/.venvs/inferd or set INFERD_VENV. Text only. Qwen3.8-27B single-file GGUF with tokenizer and chat template (Q8_0 or UD-Q4_K_M). Preview: converts to FP8 at load.",
	URL:          "https://github.com/Incept5-AI/inferd/releases/download/v0.8.2/inferd-0.8.2-spark-cuda13-arm64.tar.gz",
	Size:         419727852,
	SHA256:       "6ffea811fb92bf06c6b81d39b8f202dddc4a0afdec107fed28bbc9678bae65a1",
}

func installInferdSpark(archive, dir string) error {
	if err := unpackBundle(archive, dir, "inferd-0.8.2-spark/", "engine/build/inferd"); err != nil {
		return err
	}
	return installInferdSupervisor(dir, inferdSparkSupervisor, "tools/gguf_view.py", "engine/frontend/serve.py",
		"engine/frontend/structured.py", "engine/frontend/profiles/__init__.py", "engine/frontend/vision.py",
		"engine/frontend/vision_common.py", "engine/frontend/image_decode.py")
}

func preflightInferdSpark(ctx context.Context, dir, model string) error {
	py := inferdPython()
	if err := checkInferdPython(py, "create a "+sparkVenv); err != nil {
		return err
	}
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0700); err != nil {
		return err
	}
	check := exec.CommandContext(ctx, py, "-I", "-B", "-c", sparkCheck, model)
	check.Dir = dir
	check.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + home, "HF_HUB_OFFLINE=1", "TRANSFORMERS_OFFLINE=1"}
	if devices, ok := os.LookupEnv("CUDA_VISIBLE_DEVICES"); ok {
		check.Env = append(check.Env, "CUDA_VISIBLE_DEVICES="+devices)
	}
	if err := check.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if exit, ok := err.(*exec.ExitError); ok {
			switch exit.ExitCode() {
			case 2:
				return errors.New("inferd: requires a visible NVIDIA GB10 with CUDA 13 support (DGX Spark, driver 580+)")
			case 3:
				return errors.New("inferd: INFERD_VENV must point to a " + sparkVenv)
			case 4:
				return errors.New("inferd: choose a single-file Qwen3.8-27B GGUF with embedded tokenizer and chat template (try Q8_0 or UD-Q4_K_M)")
			}
		}
		return fmt.Errorf("inferd: checking Spark prerequisites: %w", err)
	}
	return nil
}

// Check the first visible device, just like the native server. No GPU context
// or model weights are needed to query the driver and validate the tokenizer.
const sparkCheck = `import ctypes as c, sys
from pathlib import Path
try:
    cuda = c.CDLL('libcuda.so.1')
except OSError:
    sys.exit(2)
version, device, name = c.c_int(), c.c_int(), c.create_string_buffer(256)
if (cuda.cuInit(0) or cuda.cuDriverGetVersion(c.byref(version)) or version.value < 13000
        or cuda.cuDeviceGet(c.byref(device), 0) or cuda.cuDeviceGetName(name, len(name), device)
        or b'GB10' not in name.value):
    sys.exit(2)
try:
    import fastapi, jinja2, uvicorn
    from PIL import Image
    from transformers import AutoTokenizer
except ImportError:
    sys.exit(3)
sys.path.insert(0, 'tools')
import gguf_view
model = sys.argv[1]
try:
    kv, tensors = gguf_view.read_gguf(model)
    # The shared view also accepts Qwen4 and three quants that the CUDA
    # decoder does not (Q4_1, Q5_0, Q5_1). This binary has fixed dimensions.
    if (kv.get('general.architecture') != 'qwen35' or kv.get('qwen35.embedding_length') != 5120
            or kv.get('qwen35.block_count', 0) - kv.get('qwen35.nextn_predict_layers', 0) != 64
            or not tensors or any(t in (3, 6, 7) for _, t, _ in tensors)):
        sys.exit(4)
    del kv, tensors
    view = gguf_view.build(model, Path.home() / 'gguf')
    AutoTokenizer.from_pretrained(view, local_files_only=True).get_chat_template()
except (gguf_view.Refused, ValueError, KeyError, TypeError, OSError):
    sys.exit(4)
`

// Spark's run.sh uses a detached Docker frontend with access to the user's HF
// cache. Run the shipped text frontend locally instead. The bundled GGUF view
// supplies its SNAP files; the native 27B loader reads the GGUF directly.
const inferdSparkSupervisor = inferdPreamble + `
sys.path.insert(0, 'tools')
import gguf_view
view = gguf_view.build(args.model, Path.home() / 'gguf')
# The scheduler reserves block + 1 tokens beyond prompt + completion.
# BF16 KV costs 64 KiB/token across 16 attention layers. Allow another
# sequence's worth for the prefix snapshot instead of the default 52 GiB.
capacity = int(args.max_model_len) + 2
kv_gb = (2 * capacity + 16383) // 16384
os.environ.update(CONVERT='1', MAX_CTX=str(capacity), MAX_SEQS='1', SNAPSHOTS='1',
                  KV8='0', KV_GB=str(kv_gb), VISION='0')
binary, frontend = 'engine/build/inferd', 'engine/frontend/serve.py'
native = ['-']  # no external drafter
` + inferdWorkers

package market

import (
	"archive/tar"
	"compress/gzip"
	"context"
	_ "embed"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	metalRequirements = "Apple Silicon, macOS 15+, uv and python3.12 on PATH. Installation downloads dependencies from GitHub and PyPI on this device. Use an MLX-LM compatible text model."
	metalWheel        = "vllm_metal-0.35.0-cp312-cp312-macosx_15_0_arm64.whl"
	metalCore         = "https://github.com/vllm-project/vllm/releases/download/v0.35.0/vllm-0.35.0%2Bcpu-cp38-abi3-macosx_11_0_arm64.whl#sha256=31e7b8ca7809374be4040c48911f433a8e8a1a27909e7f96231585a0388653c7"
	// Same commit as the plugin's git requirement, without invoking git or its credential helpers.
	metalMLXLM = "mlx-lm @ https://github.com/ml-explore/mlx-lm/archive/4cfc6478473b0668ede3eb0cc93f2a9181a15052.tar.gz#sha256=d6623b52ddbfbfd6059b0f3a431ad124199f71e376e3e33f1632b0ee0fb989d9\n"
)

//go:embed metal_vllm.txt
var metalVLLMPins []byte

//go:embed metal_sglang.txt
var metalSGLangPins []byte

var metalPythonBuilds = []Engine{
	{
		ID: "vllm-0.35.0-darwin-arm64-metal", Name: "vLLM", Version: "0.35.0",
		Tuning: &TuningOptions{Memory: true},
		OS:     "darwin", Arch: "arm64", Optimization: "MLX + Metal", Formats: []string{"MLX", "Safetensors"},
		Requirements: metalRequirements,
		URL:          "https://github.com/vllm-project/vllm-metal/releases/download/v0.35.0/" + metalWheel, Size: 3823270,
		SHA256: "71ae9c25f49e533e223bd4e1a7abababe79c968ec80389b7acd899ea66e352dc",
	},
	{
		ID: "sglang-1.0.1-darwin-arm64-metal", Name: "SGLang", Version: "1.0.1",
		Tuning: &TuningOptions{Memory: true, Quantization: []string{"mlx_q4", "mlx_q8"}},
		OS:     "darwin", Arch: "arm64", Optimization: "MLX + Metal", Formats: []string{"MLX", "Safetensors"},
		Requirements: metalRequirements,
		URL:          "https://codeload.github.com/sgl-project/sglang/tar.gz/refs/tags/v1.0.1", Size: 53123237,
		SHA256: "b21f713e3d50f9a85ca1331cdff369f86ee8e3cdc3a3f9af83e2a1c6f4abefd4",
	},
}

// LaunchAgents do not inherit the user's shell PATH. Look for the same
// executables in Homebrew and uv's standard per-user directory.
func metalTool(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err == nil {
		return path, nil
	}
	dirs := []string{"/opt/homebrew/bin", "/opt/homebrew/opt/python@3.12/bin"}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		dirs = append(dirs, filepath.Join(home, ".local/bin"))
	}
	for _, dir := range dirs {
		if p, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return p, nil
		}
	}
	return "", err
}

func installMetalPython(ctx context.Context, e Engine, archive, dir string) error {
	uv, err := metalTool("uv")
	if err != nil {
		return fmt.Errorf("install uv on this Mac first: %w", err)
	}
	python, err := metalTool("python3.12")
	if err != nil {
		return fmt.Errorf("install Python 3.12 on this Mac first: %w", err)
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	work := filepath.Join(dir, "build")
	if err := os.Mkdir(work, 0700); err != nil {
		return err
	}
	defer os.RemoveAll(work)
	// Keep build tools, caches and config discovery out of the user's home.
	env := []string{"HOME=" + work, "TMPDIR=" + work, "PATH=/usr/bin:/bin:/usr/sbin"}
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, uv, append([]string{"--no-config", "--no-cache", "--no-python-downloads", "--no-progress"}, args...)...)
		cmd.Dir, cmd.Env = work, env
		if _, err := cmd.Output(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if exit, ok := err.(*exec.ExitError); ok {
				return fmt.Errorf("%s: uv %s: %w: %s", e.Name, args[0], err, strings.TrimSpace(string(exit.Stderr)))
			}
			return err
		}
		return nil
	}
	venv := filepath.Join(dir, "venv")
	if err := run("venv", "--relocatable", "--python", python, venv); err != nil {
		return err
	}
	args := []string{"pip", "install", "--python", filepath.Join(venv, "bin/python"), "--constraints", "pins.txt"}
	var pins []byte
	switch e.Name {
	case "vLLM":
		pins = metalVLLMPins
		archive, err = filepath.Abs(archive)
		if err != nil {
			return err
		}
		// uv needs the original ABI-tagged wheel name, not the temporary download name.
		if err := os.Symlink(archive, filepath.Join(work, metalWheel)); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(work, "override.txt"), []byte(metalMLXLM), 0600); err != nil {
			return err
		}
		env = append(env, "SETUPTOOLS_SCM_PRETEND_VERSION_FOR_MLX_LM=0.32.3.dev12+g4cfc647")
		args = append(args, "--overrides", "override.txt", metalCore, metalWheel)
	case "SGLang":
		pins = metalSGLangPins
		if err := unpackMetalSGLang(archive, work, e.Version); err != nil {
			return err
		}
		// The release tarball has no .git metadata. Text serving needs neither
		// the optional Rust multimedia extension nor the diffusion packages.
		env = append(env, "SETUPTOOLS_SCM_PRETEND_VERSION_FOR_SGLANG="+e.Version, "SGLANG_BUILD_RUST_EXTS=none")
		args = append(args, "./python[srt_mps]")
	default:
		return fmt.Errorf("unsupported Metal engine %q", e.Name)
	}
	if err := os.WriteFile(filepath.Join(work, "pins.txt"), pins, 0600); err != nil {
		return err
	}
	return run(args...)
}

// Only extract the Python project. The source tree also contains symlinks
// for CUDA headers and development tools, neither needed on Apple Silicon.
func unpackMetalSGLang(archive, work, version string) error {
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer in.Close()
	gz, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	defer gz.Close()
	root, err := os.OpenRoot(work)
	if err != nil {
		return err
	}
	defer root.Close()
	src := &io.LimitedReader{R: gz, N: 512 << 20}
	tr := tar.NewReader(src)
	prefix := "sglang-" + version + "/"
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg || !strings.HasPrefix(h.Name, prefix+"python/") {
			continue
		}
		name := strings.TrimPrefix(h.Name, prefix)
		if !fs.ValidPath(name) || strings.Contains(name, `\`) {
			return fmt.Errorf("unsafe SGLang source path %q", h.Name)
		}
		if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		if err := writeEngineFile(root, name, tr, 0600); err != nil {
			return err
		}
	}
	if err := finishArchive(src, nil); err != nil {
		return err
	}
	return root.Rename("python/pyproject_other.toml", "python/pyproject.toml")
}

func metalPythonCommand(e Engine, dir, model, alias string, port, contextSize int) []string {
	// Invoke modules, not console scripts whose shebangs may name the staging directory.
	python := filepath.Join(dir, "venv/bin/python")
	args := []string{"/usr/bin/env", "HF_HUB_OFFLINE=1", "HF_HUB_DISABLE_TELEMETRY=1"}
	if e.Name == "SGLang" {
		args = append(args, "SGLANG_USE_MLX=1", python, "-I", "-m", "sglang.launch_server", "--model-path", model,
			"--disable-decode-cuda-graph", "--disable-prefill-cuda-graph", "--context-length", strconv.Itoa(contextSize))
	} else {
		args = append(args, "VLLM_NO_USAGE_STATS=1", python, "-I", "-m", "vllm.entrypoints.cli.main", "serve", model,
			"--max-model-len", strconv.Itoa(contextSize))
	}
	return append(args, "--host", "127.0.0.1", "--port", strconv.Itoa(port), "--served-model-name", alias)
}

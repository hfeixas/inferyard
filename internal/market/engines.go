package market

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// An Engine is one immutable build. Its ID names the installation on the agent.
type Engine struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Version      string         `json:"version"`
	OS           string         `json:"os"`
	Arch         string         `json:"arch"`
	Optimization string         `json:"optimization"`
	URL          string         `json:"url"`
	SHA256       string         `json:"sha256"`
	Size         int64          `json:"size"`
	Formats      []string       `json:"formats,omitempty"` // standalone GGUF unless specified
	Requirements string         `json:"requirements,omitempty"`
	AutoContext  bool           `json:"autoContext,omitempty"`
	Tuning       *TuningOptions `json:"tuning,omitempty"`
	Image        string         `json:"image,omitempty"` // official Docker Hub repository
	manifestSize int64
	imageID      string
	device       string // explicit llama.cpp device, not a flag supplied by a peer
	cuda13       bool   // requires NVIDIA driver R580 or newer, no CPU fallback
	sm           int    // compute capability for a single-architecture CUDA build
}

const (
	llamaRelease  = "https://github.com/ggml-org/llama.cpp/releases/download/b13368/llama-b13368-bin-"
	koboldRelease = "https://github.com/LostRuins/koboldcpp/releases/download/v1.127.1/koboldcpp-"
)

// Both ends resolve release and image pins locally; never take a URL from a peer.
var Engines = slices.Concat([]Engine{
	{
		ID: "llama-b13368-linux-amd64-cpu", Name: "llama.cpp", Version: "b13368",
		OS: "linux", Arch: "amd64", Optimization: "CPU",
		URL: llamaRelease + "ubuntu-x64.tar.gz", Size: 24501903,
		SHA256: "20bc773e5520fd593df1cd7f51d9845f4b7e565296fbda940db739727358ba83",
	},
	{
		ID: "llama-b13368-linux-amd64-vulkan", Name: "llama.cpp", Version: "b13368",
		OS: "linux", Arch: "amd64", Optimization: "Vulkan",
		URL: llamaRelease + "ubuntu-vulkan-x64.tar.gz", Size: 29003767,
		SHA256: "cf3808175fe69d93f2b5283a9585638603cb61a7b4e6bb7e03fc2f8994ebddd5",
	},
	{
		ID: "llama-b13368-linux-arm64-cpu", Name: "llama.cpp", Version: "b13368",
		OS: "linux", Arch: "arm64", Optimization: "CPU",
		URL: llamaRelease + "ubuntu-arm64.tar.gz", Size: 19904357,
		SHA256: "d8d87879ea308f4f3e6bfcd2ed2b913e39da20d1da890958607be6aa51494580",
	},
	{
		ID: "llama-b13368-linux-arm64-vulkan", Name: "llama.cpp", Version: "b13368",
		OS: "linux", Arch: "arm64", Optimization: "Vulkan",
		URL: llamaRelease + "ubuntu-vulkan-arm64.tar.gz", Size: 24392530,
		SHA256: "fc115b1915440b027e787cbeb323afca71c79f461ac3e264f0df744b0c4f31be",
	},
	{
		ID: "llama-b13368-darwin-arm64-metal", Name: "llama.cpp", Version: "b13368",
		OS: "darwin", Arch: "arm64", Optimization: "Metal",
		URL: llamaRelease + "macos-arm64.tar.gz", Size: 17629551,
		SHA256: "615d610946ca893197d29d6fe4fced29db4a65aafc06c6883617902cdf8b066c",
	},
	{
		ID: "koboldcpp-v1.127.1-linux-amd64-cpu", Name: "KoboldCpp", Version: "v1.127.1",
		OS: "linux", Arch: "amd64", Optimization: "CPU",
		URL: koboldRelease + "linux-x64-nocuda", Size: 109509352,
		SHA256: "19680f5ba85993259110408ade09d95bb9f191b1bcb372a7a2a3c02abf325e63",
	},
	{
		ID: "koboldcpp-v1.127.1-darwin-arm64-metal", Name: "KoboldCpp", Version: "v1.127.1",
		OS: "darwin", Arch: "arm64", Optimization: "Metal",
		URL: koboldRelease + "mac-arm64", Size: 75527952,
		SHA256: "66ef6d9cede102255de488bbf67fc4f785c3f2907cce7560476898abd69606f1",
	},
	inferdBuild,
	{
		ID: "splash-1.9.2-darwin-arm64", Name: "Splash", Version: "1.9.2",
		OS: "darwin", Arch: "arm64", Optimization: "Metal + DFlash2", Formats: []string{"GGUF", "MLX"},
		Requirements: "Apple M3 or newer, macOS 26.4+. Text only. Choose a supported family and its matching DFlash2 draft. Both must be on the device.",
		URL:          "https://github.com/incoai/splash/releases/download/1.9.2/splash-1.9.2-arm64-macos26.tar.gz", Size: 127448180,
		SHA256: "1fd96f5e4d5b213935544f7e42aefe32bd24be57c0cc1a780292638e532b419c",
	},
	{
		ID: "tensorfold-1.4.10-darwin-arm64", Name: "TensorFold", Version: "1.4.10",
		OS: "darwin", Arch: "arm64", Optimization: "Metal", Formats: []string{"MLX"},
		Requirements: "Apple Silicon, macOS 13+. Native Metal, no Python needed. Try mlx-community/Qwen3.5-2B-MLX-4bit. The 0.8B variant is not supported.",
		URL:          "https://github.com/ashhart/TensorFold/releases/download/v1.4.10/tensorfold-1.4.10-macos-arm64.tar.gz", Size: 26945230,
		SHA256: "f21301862de61b35a5cf7d041ef410f7d3fa334e56497450bec47e9e89ba4ab9",
	},
	{
		ID: "mlx-serve-26.12.6-darwin-arm64", Name: "mlx-serve", Version: "26.12.6",
		OS: "darwin", Arch: "arm64", Optimization: "MLX + Metal", Formats: []string{"MLX", "GGUF"},
		Requirements: "Apple Silicon, macOS 26.2+. Uses native MLX for safetensors and its bundled llama.cpp for GGUF. External plugins disabled.",
		URL:          "https://github.com/ddalcu/mlx-serve/releases/download/v26.12.6/mlx-serve-bin-macos-arm64.tar.gz", Size: 135698319,
		SHA256: "0fc4cddd1fdb2ec8735685be384a15e49909de6186fb05c8b172ffdd93635fdf",
	},
	omlxBuild,
	{
		ID: "omlx-v0.8.9-darwin-arm64-sequoia", Name: "oMLX", Version: "v0.8.9",
		OS: "darwin", Arch: "arm64", Optimization: "MLX · Sequoia",
		Formats: []string{"MLX"}, AutoContext: true, Requirements: "macOS 15 Sequoia · 2.3 GB free to install",
		URL:    "https://github.com/jundot/omlx/releases/download/v0.8.9/oMLX-0.8.9-macos15-sequoia.dmg",
		Size:   393522131,
		SHA256: "9ba54443d82b6180d3396eb689c098b026a9b15b1eb599d884a0698dd8b8f412",
	},
	{
		ID: "mistralrs-0.9.5-darwin-arm64", Name: "mistral.rs", Version: "0.9.5",
		OS: "darwin", Arch: "arm64", Optimization: "Metal",
		Requirements: "Apple Silicon. Use a supported GGUF with an embedded tokenizer and chat template.",
		URL:          "https://github.com/EricLBuehler/mistral.rs/releases/download/v0.9.5/mistralrs-metal-aarch64-apple-darwin.tar.gz", Size: 50526033,
		SHA256: "dcfb2e6c43692e391e3bfa8a0f1e3140447a492d5af0ae00731476eb67641815",
	},
	ollamaBuild("arm64", "Metal"),
	ollamaBuild("amd64", "CPU"),
}, linuxBuilds, mlxServeLinux, ollamaLinux, metalPythonBuilds, imageBuilds)

func ollamaBuild(arch, backend string) Engine {
	return Engine{
		ID: "ollama-0.40.26-darwin-" + arch, Name: "Ollama", Version: "0.40.26",
		OS: "darwin", Arch: arch, Optimization: backend,
		Requirements: "macOS 14+. Uses a private, local-only model store. Your existing Ollama models and server are not changed.",
		URL:          "https://github.com/ollama/ollama/releases/download/v0.40.26/ollama-darwin.tgz", Size: 199141603,
		SHA256: "9398294c675959cbe0e01aa87682dc01efd36a38d307eaa7ce1ba4bae040ab3c",
	}
}

func (e Engine) Supports(f File) bool {
	if f.Format == "" {
		return len(e.Formats) == 0 || slices.Contains(e.Formats, "GGUF")
	}
	return slices.Contains(e.Formats, f.Format)
}

// Preflight checks device-local prerequisites before disrupting a running model.
func (e Engine) Preflight(ctx context.Context, root, model string) error {
	switch e.Name {
	case "inferd":
		if e.OS == "linux" {
			return preflightInferdSpark(ctx, filepath.Join(root, e.ID), model)
		}
		return preflightInferd(ctx, filepath.Join(root, e.ID), model)
	case "oMLX", "Splash":
		if strings.ContainsAny(root, ",:") {
			return fmt.Errorf("%s needs a data directory without commas or colons", e.Name)
		}
	case "mistral.rs":
		if strings.Contains(root, ";") {
			return errors.New("mistral.rs needs a data directory without semicolons")
		}
	}
	if e.cuda13 {
		if err := e.checkCUDA(ctx); err != nil {
			return err
		}
	}
	if e.Image != "" {
		return e.checkImage(ctx, model)
	}
	return nil
}

func FindEngine(id string) (Engine, bool) {
	for _, e := range Engines {
		if e.ID == id {
			return e, true
		}
	}
	return Engine{}, false
}

// ModelID is the ID reported by GET /v1/models. KoboldCpp adds its own namespace.
func (e Engine) ModelID(alias string) string {
	if e.Name == "mistral.rs" {
		// The other ID advertised for a local GGUF is its absolute directory.
		return "default"
	}
	if e.Name == "Splash" {
		return "local/" + alias
	}
	if e.Name == "Ollama" {
		return "yard-" + strings.ToLower(strings.ReplaceAll(alias, "+", "-")) + ":latest"
	}
	if e.Name == "KoboldCpp" && !strings.HasPrefix(alias, "koboldcpp/") {
		return "koboldcpp/" + alias
	}
	return alias
}

func (e Engine) Command(dir, model, alias string, port, context int) []string {
	addr, length := strconv.Itoa(port), strconv.Itoa(context)
	switch e.Name {
	case "vLLM", "SGLang":
		if e.Image != "" {
			return e.imageCommand(model, alias, addr, length)
		}
		return metalPythonCommand(e, dir, model, alias, port, context)
	case "inferd":
		return inferdCommand(dir, model, alias, port, context)
	case "oMLX":
		return omlxCommand(dir, model, alias, port, context)
	case "Splash":
		return []string{filepath.Join(dir, "python/bin/python3"), "-I", "-B", filepath.Join(dir, "install/launcher.py"), "serve",
			"--model", e.ModelID(alias), "--model-dir", model, "--host", "127.0.0.1", "--port", addr, "--max-context", length, "--language-only", "--offline", "--no-webui"}
	case "TensorFold":
		args := []string{filepath.Join(dir, "bin/tensorfold-native"), "serve", model, "--name", alias, "--host", "127.0.0.1", "--port", addr,
			"--context", length, "--parallel", "1", "--no-update-check"}
		if e.OS == "linux" {
			return append(args, "--backend", "cuda")
		}
		return args
	case "mlx-serve":
		bin := "mlx-serve"
		if e.OS == "linux" {
			bin = mlxLinuxExecutable
		}
		return []string{filepath.Join(dir, bin), "--serve", "--model", model, "--host", "127.0.0.1", "--port", addr, "--ctx-size", length, "--no-plugins"}
	case "mistral.rs":
		args := []string{filepath.Join(dir, "mistralrs"), "serve", "--quantized-file", model, "--host", "127.0.0.1", "--port", addr,
			"--max-model-len", length, "--token-source", "none", "--no-ui"}
		if e.Optimization == "Metal" {
			// v0.9.5 otherwise fills available unified memory with paged KV
			// for up to 32 sequences, regardless of the per-request limit.
			args = append(args, "--max-seqs", "1", "--kv-cache", length+"tokens", "--prefix-cache-n", "0")
		}
		return args
	case "Ollama":
		bin := "ollama"
		if e.OS == "linux" {
			bin = "bin/ollama"
		}
		return []string{"/usr/bin/env", "OLLAMA_HOST=127.0.0.1:" + addr, "OLLAMA_MODELS=" + filepath.Join(filepath.Dir(model), "ollama"),
			"OLLAMA_CONTEXT_LENGTH=" + length, "OLLAMA_NO_CLOUD=1", "OLLAMA_KEEP_ALIVE=-1", filepath.Join(dir, bin), "serve"}
	case "KoboldCpp":
		// --hordemodelname controls the local API name too. Joining the Horde
		// requires separate credentials and a worker name, neither supplied.
		args := []string{filepath.Join(dir, "koboldcpp"), "--host", "127.0.0.1", "--port", addr,
			"--model", model, "--hordemodelname", e.ModelID(alias), "--contextsize", length,
			"--skiplauncher", "--quiet"}
		switch e.Optimization {
		case "Metal":
			return append(args, "--gpulayers", "-1")
		case "Vulkan":
			return append(args, "--gpulayers", "-1", "--usevulkan")
		case "CUDA", "CUDA 11":
			return append(args, "--gpulayers", "-1", "--usecuda")
		default:
			return append(args, "--usecpu")
		}
	case "llama.cpp":
	default:
		return nil
	}

	args := []string{filepath.Join(dir, "llama-server"), "--host", "127.0.0.1", "--port", addr,
		"--model", model, "--alias", alias, "--ctx-size", length, "--parallel", "1", "--offline", "--no-ui"}
	// OpenVINO selects its own device by environment, not --device.
	if e.Optimization == "OpenVINO GPU" {
		return append([]string{"/usr/bin/env", "GGML_OPENVINO_DEVICE=GPU"}, args...)
	}
	device, layers := e.device, "auto"
	switch e.Optimization {
	case "CPU":
		device, layers = "none", "0"
	case "Metal":
		device = "MTL0"
	case "Vulkan":
		device = "Vulkan0"
	}
	return append(args, "--device", device, "--gpu-layers", layers)
}

// ReceiveBuild verifies the entire transfer before invoking any installer.
// Only the caller promotes the private staging directory on success.
func (e Engine) ReceiveBuild(ctx context.Context, src io.Reader, archive, dir string) error {
	if e.Image != "" {
		return e.installImage(ctx, archive, src)
	}
	if err := Receive(archive, src, e.Size, e.SHA256); err != nil {
		return err
	}
	if e.Name == "vLLM" || e.Name == "SGLang" {
		return installMetalPython(ctx, e, archive, dir)
	}
	return e.installBundle(archive, dir)
}

func (e Engine) installBundle(archive, dir string) error {
	switch e.Name {
	case "inferd":
		if e.OS == "linux" {
			return installInferdSpark(archive, dir)
		}
		return installInferd(archive, dir)
	case "oMLX":
		return installOMLX(archive, dir)
	case "Splash":
		return unpackBundle(archive, dir, "splash-"+e.Version+"-arm64-macos26/", "engine/splash")
	case "TensorFold":
		platform := "macos-arm64"
		if e.OS == "linux" {
			platform = "linux-" + linuxMachine(e.Arch)
		}
		return unpackBundle(archive, dir, "tensorfold-"+e.Version+"-"+platform+"/", "bin/tensorfold-native")
	case "mlx-serve":
		if e.OS == "linux" {
			return unpackBundle(archive, dir, "", mlxLinuxExecutable)
		}
		return unpackBundle(archive, dir, "mlx-serve-macos-arm64/", "mlx-serve")
	case "mistral.rs":
		if e.sm != 0 {
			return unpackBundleLimit(archive, dir, "./", "mistralrs", 2<<30)
		}
		return unpackBundle(archive, dir, "", "mistralrs")
	case "Ollama":
		if e.OS == "linux" {
			return installOllamaLinux(archive, dir, "/usr/bin/zstd")
		}
		return unpackBundle(archive, dir, "", "ollama")
	case "llama.cpp":
		if e.Optimization == "OpenVINO GPU" {
			// Contains nested redistribution notices and plugin libraries.
			return unpackBundle(archive, dir, "llama-"+e.Version+"/", "llama-server")
		}
	case "KoboldCpp":
	default:
		return errors.New("unrecognized engine")
	}
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer in.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if e.Name == "KoboldCpp" {
		return writeEngineFile(root, "koboldcpp", in, 0700)
	}
	gz, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	defer gz.Close()
	// Bound gzip expansion including tar metadata, and read through its
	// checksum even if the tar end marker appears before the end of the stream.
	limit := int64(128 << 20)
	if e.device != "" {
		limit = 384 << 20
		if e.device == "ROCm0" {
			limit = 2304 << 20
		}
	}
	src := &io.LimitedReader{R: gz, N: limit}
	return finishArchive(src, unpackLlama(root, src, "llama-"+e.Version+"/"))
}

func finishArchive(src *io.LimitedReader, unpackErr error) error {
	if unpackErr != nil {
		return unpackErr
	}
	if _, err := io.Copy(io.Discard, src); err != nil {
		return err
	}
	if src.N == 0 {
		return errors.New("oversized engine archive")
	}
	return nil
}

// Preserve the runtime layout, never archive ownership, special files or
// out-of-tree links. All tar input is already pinned and SHA-256 verified.
func unpackBundle(archive, dir, prefix, executable string) error {
	return unpackBundleLimit(archive, dir, prefix, executable, 768<<20)
}

func unpackBundleLimit(archive, dir, prefix, executable string, limit int64) error {
	in, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer in.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	gz, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	defer gz.Close()
	src := &io.LimitedReader{R: gz, N: limit}
	return finishArchive(src, unpackTree(root, src, prefix, executable))
}

func unpackTree(root *os.Root, src *io.LimitedReader, prefix, executable string) error {
	tr := tar.NewReader(src)
	parent := "."
	for count := 0; ; count++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if count >= 16384 || h.Size > src.N {
			return errors.New("oversized engine release")
		}
		if h.Typeflag == tar.TypeDir && h.Name == prefix {
			continue
		}
		name, ok := strings.CutPrefix(strings.TrimSuffix(h.Name, "/"), prefix)
		if !ok || !fs.ValidPath(name) || name == "." || strings.Contains(name, `\`) {
			return fmt.Errorf("unsafe engine archive path %q", h.Name)
		}
		// Some release archives omit directory headers entirely. Avoid walking
		// the same path per file in large Python and CUDA library bundles.
		if p := filepath.Dir(name); p != parent {
			if err := root.MkdirAll(p, 0700); err != nil {
				return err
			}
			parent = p
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0700)
		case tar.TypeReg:
			mode := os.FileMode(0600)
			if h.Mode&0111 != 0 {
				mode = 0700
			}
			err = writeEngineFile(root, name, tr, mode)
		case tar.TypeSymlink:
			target := strings.TrimPrefix(h.Linkname, "./")
			if !fs.ValidPath(target) || target == "." || strings.ContainsAny(target, `/\`) {
				return fmt.Errorf("unsafe engine archive link %q", h.Linkname)
			}
			err = root.Symlink(target, name)
		default:
			return fmt.Errorf("unsupported engine archive entry %q", name)
		}
		if err != nil {
			return err
		}
	}
	info, err := root.Lstat(executable)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0100 == 0 || info.Size() == 0 {
		return fmt.Errorf("missing executable %s", executable)
	}
	return nil
}

func writeEngineFile(root *os.Root, name string, src io.Reader, mode os.FileMode) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, src)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// The release has one flat directory. Keep the server and adjacent shared
// libraries ($ORIGIN on Linux, @loader_path on macOS), not the other CLIs.
func unpackLlama(root *os.Root, src *io.LimitedReader, prefix string) error {
	tr := tar.NewReader(src)
	var server bool
	for count := 0; ; count++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if count >= 256 || h.Size > src.N {
			return errors.New("oversized llama.cpp archive")
		}
		if h.Typeflag == tar.TypeDir && h.Name == prefix {
			continue
		}
		name, ok := strings.CutPrefix(h.Name, prefix)
		if !ok || name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			return fmt.Errorf("unexpected llama.cpp archive path %q", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeReg:
			mode := os.FileMode(0600)
			if name == "llama-server" {
				mode = 0700
				server = h.Size > 0
			} else if name != "LICENSE" && !strings.HasPrefix(name, "lib") {
				continue
			}
			if err := writeEngineFile(root, name, tr, mode); err != nil {
				return err
			}
		case tar.TypeSymlink:
			// Versioned libraries can have two levels of forward aliases. Both
			// ends of every link must be sibling library names, never paths.
			if !strings.HasPrefix(name, "lib") || !strings.HasPrefix(h.Linkname, "lib") || strings.ContainsAny(h.Linkname, `/\`) {
				return fmt.Errorf("unsafe llama.cpp library link %q -> %q", name, h.Linkname)
			}
			if err := root.Symlink(h.Linkname, name); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unexpected llama.cpp archive entry %q", h.Name)
		}
	}
	if !server {
		return errors.New("llama-server missing from release")
	}
	return nil
}

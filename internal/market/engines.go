package market

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// An Engine is one immutable build. Its ID names the installation on the agent.
type Engine struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Version      string `json:"version"`
	OS           string `json:"os"`
	Arch         string `json:"arch"`
	Optimization string `json:"optimization"`
	URL          string `json:"url"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size"`
}

const (
	llamaRelease  = "https://github.com/ggml-org/llama.cpp/releases/download/b13368/llama-b13368-bin-"
	koboldRelease = "https://github.com/LostRuins/koboldcpp/releases/download/v1.127.1/koboldcpp-"
)

// Pins are the official GitHub release assets' browser_download_url, digest and
// size. Both ends resolve IDs locally; never take a download URL from a peer.
var Engines = []Engine{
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
	if e.Name == "KoboldCpp" && !strings.HasPrefix(alias, "koboldcpp/") {
		return "koboldcpp/" + alias
	}
	return alias
}

func (e Engine) Command(dir, model, alias string, port, context int) []string {
	if e.Name == "KoboldCpp" {
		// --hordemodelname controls the local API name too. Joining the Horde
		// requires separate credentials and a worker name, neither supplied.
		args := []string{filepath.Join(dir, "koboldcpp"), "--host", "127.0.0.1", "--port", strconv.Itoa(port),
			"--model", model, "--hordemodelname", e.ModelID(alias), "--contextsize", strconv.Itoa(context),
			"--skiplauncher", "--quiet"}
		if e.Optimization == "Metal" {
			return append(args, "--gpulayers", "-1") // automatic offload on Apple Silicon
		}
		return append(args, "--usecpu")
	}

	// Select the backend explicitly so a missing Vulkan driver doesn't quietly
	// turn a requested GPU run into a CPU run. Fit layers to available memory.
	device, layers := "none", "0"
	switch e.Optimization {
	case "Metal":
		device, layers = "MTL0", "auto"
	case "Vulkan":
		device, layers = "Vulkan0", "auto"
	}
	return []string{filepath.Join(dir, "llama-server"), "--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"--model", model, "--alias", alias, "--ctx-size", strconv.Itoa(context), "--parallel", "1",
		"--device", device, "--gpu-layers", layers, "--offline", "--no-ui"}
}

// Install takes an already size- and digest-checked download and the caller's
// private, empty staging directory. Only the caller promotes it on success.
func (e Engine) Install(archive, dir string) error {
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
	src := &io.LimitedReader{R: gz, N: 128 << 20}
	if err := unpackLlama(root, src, "llama-"+e.Version+"/"); err != nil {
		return err
	}
	if _, err := io.Copy(io.Discard, src); err != nil {
		return err
	}
	if src.N == 0 {
		return errors.New("oversized llama.cpp archive")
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
func unpackLlama(root *os.Root, src io.Reader, prefix string) error {
	tr := tar.NewReader(src)
	var server bool
	var remaining int64 = 128 << 20
	for count := 0; ; count++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if count >= 256 || h.Size > remaining {
			return errors.New("oversized llama.cpp archive")
		}
		remaining -= h.Size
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

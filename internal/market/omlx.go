package market

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

var omlxBuild = Engine{
	ID: "omlx-v0.8.9-darwin-arm64-mlx", Name: "oMLX", Version: "v0.8.9",
	OS: "darwin", Arch: "arm64", Optimization: "MLX",
	Formats: []string{"MLX"}, AutoContext: true, Requirements: "macOS 26 or 27 · 2.3 GB free to install",
	URL:    "https://github.com/jundot/omlx/releases/download/v0.8.9/oMLX-0.8.9-macos26-27.dmg",
	Size:   405651272,
	SHA256: "a8d48a76ebf0253cea0bbca61ebe8d3c39af0c19877b63ffca7676080a6264f9",
}

const omlxCLI = "Contents/MacOS/omlx-cli"

func omlxCommand(dir, model, alias string, port, context int) []string {
	// The bundled wrapper uses its own Python. Serve discovers the alias as
	// a child of --model-dir and persists CLI overrides under --base-path.
	return []string{filepath.Join(dir, "oMLX.app", omlxCLI), "serve", "--headless",
		"--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"--base-path", filepath.Join(dir, "data"), "--model-dir", filepath.Dir(model),
		"--no-hf-cache", "--no-cache"}
}

func installOMLX(archive, dir string) (err error) {
	mount, err := os.MkdirTemp("", "inferyard-omlx-*")
	if err != nil {
		return err
	}
	defer os.Remove(mount) // never recurse into a mount if detach fails
	if err := omlxTool("/usr/bin/hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", mount, archive); err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, omlxTool("/usr/bin/hdiutil", "detach", mount))
	}()

	// Ignore the image's /Applications shortcut. Preserve the entire signed
	// app (including the CLI wrapper's extended attributes) with ditto.
	src := filepath.Join(mount, "oMLX.app")
	if err := validateOMLXApp(src); err != nil {
		return err
	}
	dst := filepath.Join(dir, "oMLX.app")
	if err := os.Mkdir(dst, 0700); err != nil {
		return err
	}
	if err := omlxTool("/usr/bin/ditto", src, dst); err != nil {
		return err
	}
	return omlxTool("/usr/bin/codesign", "--verify", "--strict",
		`-R=anchor apple generic and identifier "app.omlx" and certificate leaf[subject.OU] = "PSK5Q5T46L"`, dst)
}

func omlxTool(tool string, args ...string) error {
	out, err := exec.Command(tool, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("oMLX %s: %w: %s", filepath.Base(tool), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// The pinned read-only bundle has about 53,500 entries and 1.77 GB of data.
// Python uses relative links, including a link through another alias. Resolve
// each chain inside the app before copying anything from the image.
func validateOMLXApp(app string) error {
	info, err := os.Lstat(app)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("expected an oMLX app directory")
	}
	root, err := os.OpenRoot(app)
	if err != nil {
		return err
	}
	defer root.Close()
	cli, err := root.Lstat(omlxCLI)
	if err != nil {
		return err
	}
	if !cli.Mode().IsRegular() || cli.Mode()&0100 == 0 || cli.Size() == 0 {
		return errors.New("invalid oMLX CLI executable")
	}
	entries, remaining := 65536, int64(2<<30)
	return fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		entries--
		if entries < 0 {
			return errors.New("too many oMLX bundle entries")
		}
		if d.IsDir() {
			return nil
		}
		file, err := root.Stat(name)
		if err != nil {
			return err
		}
		if !file.Mode().IsRegular() || file.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
			return fmt.Errorf("unsafe oMLX bundle entry %q", name)
		}
		remaining -= file.Size()
		if remaining < 0 {
			return errors.New("oversized oMLX app bundle")
		}
		return nil
	})
}

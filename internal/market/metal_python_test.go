package market

import (
	"archive/tar"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestMetalPythonOfflineCommand(t *testing.T) {
	for _, e := range metalPythonBuilds {
		t.Run(e.Name, func(t *testing.T) {
			const model = "/models/local text"
			args := metalPythonCommand(e, "/installed/Metal engine", model, "local-alias", 24199, 3072)
			python := slices.Index(args, "/installed/Metal engine/venv/bin/python")
			if python < 2 || args[0] != "/usr/bin/env" || !slices.Contains(args[:python], "HF_HUB_OFFLINE=1") {
				t.Fatalf("not launching offline from promoted venv: %q", args)
			}
			contextFlag, modelFlag := "--max-model-len", "serve"
			if e.Name == "SGLang" {
				contextFlag, modelFlag = "--context-length", "--model-path"
				if !slices.Contains(args[:python], "SGLANG_USE_MLX=1") {
					t.Fatalf("MLX not enabled: %q", args)
				}
			}
			for flag, want := range map[string]string{modelFlag: model, contextFlag: "3072", "--host": "127.0.0.1", "--port": "24199", "--served-model-name": "local-alias"} {
				i := slices.Index(args, flag)
				if i <= python || i+1 >= len(args) || args[i+1] != want {
					t.Errorf("want %s %q in %q", flag, want, args)
				}
			}
		})
	}
}

func TestMetalSGLangSource(t *testing.T) {
	const prefix = "sglang-1/python/"
	other := tar.Header{Name: prefix + "pyproject_other.toml", Typeflag: tar.TypeReg}
	dir := t.TempDir()
	archive := llamaArchive(t, other,
		tar.Header{Name: prefix + "pyproject.toml", Typeflag: tar.TypeReg},
		tar.Header{Name: prefix + "unused", Typeflag: tar.TypeSymlink, Linkname: "../../outside"},
	)
	if err := unpackMetalSGLang(archive, dir, "1"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "python/pyproject.toml")); err != nil || string(got) != other.Name {
		t.Fatalf("did not select non-CUDA manifest: %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "python/unused")); !os.IsNotExist(err) {
		t.Fatalf("extracted source symlink: %v", err)
	}
	for _, name := range []string{prefix + "../override.txt", prefix + "../../outside", other.Name} {
		bad := llamaArchive(t, other, tar.Header{Name: name, Typeflag: tar.TypeReg})
		if err := unpackMetalSGLang(bad, t.TempDir(), "1"); err == nil {
			t.Errorf("accepted unsafe or duplicate entry %q", name)
		}
	}
}

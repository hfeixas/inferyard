package market

import (
	"archive/tar"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestInstallOllamaLinux(t *testing.T) {
	zstd, err := exec.LookPath("zstd")
	if err != nil {
		t.Skip("zstd not installed")
	}

	// Both releases omit the bin/ and lib/ollama/ directory headers.
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, h := range []tar.Header{
		{Name: "bin/ollama", Typeflag: tar.TypeReg, Mode: 0755, Size: 1},
		{Name: "lib/ollama/GO_LICENSE", Typeflag: tar.TypeReg, Size: 1},
		{Name: "lib/ollama/cuda_v13/", Typeflag: tar.TypeDir},
		{Name: "lib/ollama/cuda_v13/libcublas.so.13", Typeflag: tar.TypeSymlink, Linkname: "./libcublas.so.13.1.1.3"},
		{Name: "lib/ollama/cuda_v13/libcublas.so.13.1.1.3", Typeflag: tar.TypeReg, Size: 1},
	} {
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(zstd, "--stdout")
	cmd.Stdin = &buf
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "download")
	if err := os.WriteFile(archive, data, 0600); err != nil {
		t.Fatal(err)
	}
	e := ollamaLinux[0]
	dir := t.TempDir()
	if err := installOllamaLinux(archive, dir, zstd); err != nil {
		t.Fatal(err)
	}
	args := e.Command(dir, "/m.gguf", "m", 8080, 4096)
	if info, err := os.Stat(args[len(args)-2]); err != nil || info.Mode()&0100 == 0 {
		t.Fatalf("server not executable: %v (%v)", info, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "lib/ollama/cuda_v13/libcublas.so.13")); err != nil || string(got) != "x" {
		t.Fatalf("CUDA library: %q, %v", got, err)
	}

	// A complete tar followed by an invalid zstd frame must fail at Wait.
	if err := os.WriteFile(archive, append(data, "broken frame"...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := installOllamaLinux(archive, t.TempDir(), zstd); err == nil {
		t.Fatal("accepted a corrupt zstd stream")
	}
}

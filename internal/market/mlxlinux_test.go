package market

import (
	"archive/tar"
	"os"
	"path/filepath"
	"testing"
)

func TestInstallMLXLinuxImplicitParents(t *testing.T) {
	archive := llamaArchive(t,
		tar.Header{Name: "zig-out/bin/mlx-serve", Mode: 0755, Typeflag: tar.TypeReg},
		tar.Header{Name: "lib/mlx/lib/", Typeflag: tar.TypeDir},
		tar.Header{Name: "lib/mlx/lib/libmlx.so", Typeflag: tar.TypeReg},
		tar.Header{Name: "lib/mlx/include/", Typeflag: tar.TypeDir},
		tar.Header{Name: "lib/mlx/include/kernel.cuh", Typeflag: tar.TypeReg},
		tar.Header{Name: "lib/llama/lib/", Typeflag: tar.TypeDir},
		tar.Header{Name: "lib/llama/lib/libllama.so.1", Typeflag: tar.TypeSymlink, Linkname: "libllama.so.1.2.0"},
		tar.Header{Name: "lib/llama/lib/libllama.so.1.2.0", Typeflag: tar.TypeReg},
	)
	dir := t.TempDir()
	e := mlxServeLinux[0]
	if err := e.installBundle(archive, dir); err != nil {
		t.Fatal(err)
	}
	bin := e.Command(dir, "/models/model.gguf", "model", 8080, 4096)[0]
	if info, err := os.Stat(bin); err != nil || info.Mode()&0100 == 0 {
		t.Fatalf("cannot launch %s: %v (%v)", bin, err, info)
	}
	for _, name := range []string{"lib/mlx/lib/libmlx.so", "lib/mlx/include/kernel.cuh", "lib/llama/lib/libllama.so.1"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

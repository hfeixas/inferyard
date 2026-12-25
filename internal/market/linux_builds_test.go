package market

import (
	"archive/tar"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTensorFoldLinux(t *testing.T) {
	for arch, platform := range map[string]string{"amd64": "linux-x86_64", "arm64": "linux-aarch64"} {
		t.Run(arch, func(t *testing.T) {
			var build Engine
			for _, e := range Engines {
				if e.Name == "TensorFold" && e.OS == "linux" && e.Arch == arch {
					build = e
					break
				}
			}
			if !build.Supports(File{Format: "MLX"}) || build.Supports(File{}) {
				t.Fatalf("no TensorFold CUDA build for MLX on %s", arch)
			}
			prefix := "tensorfold-" + build.Version + "-" + platform
			if !strings.HasSuffix(build.URL, "/"+prefix+".tar.gz") {
				t.Fatalf("wrong release for %s: %s", platform, build.URL)
			}
			archive := llamaArchive(t,
				tar.Header{Name: prefix + "/bin/tensorfold-native", Typeflag: tar.TypeReg, Mode: 0755},
				tar.Header{Name: prefix + "/lib/libtfgrammar.so", Typeflag: tar.TypeReg},
			)
			dir := t.TempDir()
			if err := build.installBundle(archive, dir); err != nil {
				t.Fatal(err)
			}
			cmd := build.Command(dir, "/models/Qwen", "qwen", 8080, 4096)
			if info, err := os.Stat(cmd[0]); err != nil || info.Mode()&0100 == 0 {
				t.Fatalf("cannot run %s: %v", cmd[0], err)
			}
			if _, err := os.Stat(filepath.Join(dir, "lib/libtfgrammar.so")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CUDA_VISIBLE_DEVICES", "-1")
			if err := build.Preflight(t.Context(), dir, cmd[2]); err == nil || !strings.Contains(err.Error(), "CUDA_VISIBLE_DEVICES") {
				t.Fatalf("expected hidden GPU rejection before switching: %v", err)
			}
		})
	}
}

func TestCUDADriverAndComputeCapability(t *testing.T) {
	for _, tc := range []struct {
		sm     int
		report string
		ok     bool
	}{
		{0, "575.57.08, 8.6\n", false},
		{0, "580.65.06, 8.6\n", true},
		{121, "580.65.06, 12.0\n", false},
		{121, "580.65.06, 12.1\n", true},
		{89, "590.44, 8.6\n590.44, 8.9\n", true},
		{86, "590.44, N/A", false},
		{0, "No devices were found", false},
	} {
		e := Engine{sm: tc.sm}
		if err := e.checkGPUs(tc.report); (err == nil) != tc.ok {
			t.Errorf("SM %d, %q: %v", tc.sm, tc.report, err)
		}
	}
}

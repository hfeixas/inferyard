package market

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestEngineCommands(t *testing.T) {
	for _, e := range Engines {
		t.Run(e.ID, func(t *testing.T) {
			const model = "/models/My model.gguf"
			args := e.Command("/opt/engines", model, "my-model-83", 23456, 8192)
			flag := func(name, want string) {
				t.Helper()
				i := slices.Index(args, name)
				if i < 0 || i+1 >= len(args) || args[i+1] != want {
					t.Errorf("want %s %q in %q", name, want, args)
				}
			}
			flag("--host", "127.0.0.1")
			flag("--port", "23456")
			flag("--model", model)
			wantID := "my-model-83"
			switch e.Name {
			case "KoboldCpp":
				wantID = "koboldcpp/" + wantID
				flag("--hordemodelname", wantID)
				flag("--contextsize", "8192")
				if e.Optimization == "Metal" {
					flag("--gpulayers", "-1")
				} else if !slices.Contains(args, "--usecpu") {
					t.Errorf("expected CPU-only run: %q", args)
				}
			case "llama.cpp":
				flag("--alias", wantID)
				flag("--ctx-size", "8192")
				switch e.Optimization {
				case "CPU":
					flag("--device", "none")
				case "Vulkan":
					flag("--device", "Vulkan0")
				case "Metal":
					flag("--device", "MTL0")
				}
			}
			if got := e.ModelID("my-model-83"); got != wantID {
				t.Errorf("advertised ID %q, server returns %q", got, wantID)
			}
		})
	}
}

func TestInstallKoboldStandalone(t *testing.T) {
	e := Engine{Name: "KoboldCpp"}
	archive := filepath.Join(t.TempDir(), "download")
	if err := os.WriteFile(archive, []byte("standalone executable"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := e.Install(archive, dir); err != nil {
		t.Fatal(err)
	}
	bin := e.Command(dir, "/m.gguf", "m", 8080, 4096)[0]
	if got, err := os.ReadFile(bin); err != nil || string(got) != "standalone executable" {
		t.Fatalf("installed %q: %v", got, err)
	}
	if info, err := os.Stat(bin); err != nil || info.Mode()&0100 == 0 {
		t.Fatalf("server not executable: %v (%v)", info, err)
	}
	if err := e.Install(archive, dir); err == nil {
		t.Fatal("overwrote existing executable")
	}
}

func llamaArchive(t *testing.T, headers ...tar.Header) string {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "release-*")
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	for _, h := range headers {
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(h.Name))
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(h.Name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, err := range []error{tw.Close(), gz.Close(), file.Close()} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return file.Name()
}

func TestInstallLlamaLibraryAliases(t *testing.T) {
	e := Engine{Name: "llama.cpp", Version: "b1"}
	archive := llamaArchive(t,
		tar.Header{Name: "llama-b1/", Typeflag: tar.TypeDir},
		tar.Header{Name: "llama-b1/libggml.so", Typeflag: tar.TypeSymlink, Linkname: "libggml.so.1"},
		tar.Header{Name: "llama-b1/libggml.so.1", Typeflag: tar.TypeSymlink, Linkname: "libggml.so.1.3.0"},
		tar.Header{Name: "llama-b1/llama-server", Typeflag: tar.TypeReg},
		tar.Header{Name: "llama-b1/libggml.so.1.3.0", Typeflag: tar.TypeReg},
	)
	dir := t.TempDir()
	if err := e.Install(archive, dir); err != nil {
		t.Fatal(err)
	}
	bin := e.Command(dir, "/m.gguf", "m", 8080, 4096)[0]
	if info, err := os.Stat(bin); err != nil || info.Mode()&0100 == 0 {
		t.Fatalf("server not executable: %v (%v)", info, err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "libggml.so"))
	if err != nil || string(got) != "llama-b1/libggml.so.1.3.0" {
		t.Fatalf("library link resolved to %q: %v", got, err)
	}
}

func TestInstallLlamaRejectsUnsafeEntries(t *testing.T) {
	e := Engine{Name: "llama.cpp", Version: "b1"}
	server := tar.Header{Name: "llama-b1/llama-server", Typeflag: tar.TypeReg}
	for name, bad := range map[string]tar.Header{
		"traversal":        {Name: "llama-b1/../libevil", Typeflag: tar.TypeReg},
		"absolute":         {Name: "/libevil", Typeflag: tar.TypeReg},
		"escaping alias":   {Name: "llama-b1/libggml.so", Typeflag: tar.TypeSymlink, Linkname: "lib/../../outside"},
		"executable alias": {Name: server.Name, Typeflag: tar.TypeSymlink, Linkname: "libggml.so"},
		"hard link":        {Name: "llama-b1/libggml.so", Typeflag: tar.TypeLink, Linkname: "../outside"},
		"duplicate":        server,
	} {
		t.Run(name, func(t *testing.T) {
			if err := e.Install(llamaArchive(t, server, bad), t.TempDir()); err == nil {
				t.Fatal("accepted unsafe release")
			}
		})
	}
	if err := e.Install(llamaArchive(t), t.TempDir()); err == nil {
		t.Fatal("accepted release without server")
	}
}

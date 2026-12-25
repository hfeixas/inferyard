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
			if e.Name != "Ollama" {
				if e.Image != "" {
					flag("--publish", "127.0.0.1:23456:23456")
					flag("--host", "0.0.0.0")
					flag("--mount", "type=bind,src="+model+",dst=/weights,readonly")
					flag("--load-format", "safetensors")
				} else {
					flag("--host", "127.0.0.1")
				}
				flag("--port", "23456")
			}
			wantID := "my-model-83"
			switch e.Name {
			case "vLLM", "SGLang":
				flag("--served-model-name", wantID)
				if e.Name == "vLLM" {
					flag("--max-model-len", "8192")
				} else {
					flag("--context-length", "8192")
				}
			case "Ollama":
				wantID = "yard-my-model-83:latest"
				for _, env := range []string{"OLLAMA_HOST=127.0.0.1:23456", "OLLAMA_MODELS=/models/ollama", "OLLAMA_CONTEXT_LENGTH=8192", "OLLAMA_NO_CLOUD=1"} {
					if !slices.Contains(args, env) {
						t.Errorf("missing %s in %q", env, args)
					}
				}
			case "Splash":
				wantID = "local/" + wantID
				flag("--model", wantID)
				flag("--model-dir", model)
				flag("--max-context", "8192")
			case "oMLX":
				flag("--model-dir", "/models")
			case "mlx-serve":
				flag("--model", model)
				flag("--ctx-size", "8192")
			case "TensorFold":
				if args[1] != "serve" || args[2] != model {
					t.Fatalf("not serving local weights: %q", args)
				}
				flag("--name", wantID)
				flag("--context", "8192")
				if e.OS == "linux" {
					flag("--backend", "cuda")
				}
			case "inferd":
				flag("--model", model)
				flag("--name", wantID)
				flag("--max-model-len", "8192")
			case "mistral.rs":
				wantID = "default"
				flag("--quantized-file", model)
				flag("--max-model-len", "8192")
			case "KoboldCpp":
				flag("--model", model)
				wantID = "koboldcpp/" + wantID
				flag("--hordemodelname", wantID)
				flag("--contextsize", "8192")
				if e.Optimization != "CPU" {
					flag("--gpulayers", "-1")
				}
				backend := map[string]string{"CPU": "--usecpu", "Vulkan": "--usevulkan", "CUDA": "--usecuda", "CUDA 11": "--usecuda"}[e.Optimization]
				if backend != "" && !slices.Contains(args, backend) {
					t.Errorf("missing %s in %q", backend, args)
				}
			case "llama.cpp":
				flag("--model", model)
				flag("--alias", wantID)
				flag("--ctx-size", "8192")
				switch e.Optimization {
				case "CPU":
					flag("--device", "none")
				case "Vulkan":
					flag("--device", "Vulkan0")
				case "Metal":
					flag("--device", "MTL0")
				case "CUDA 12.8", "CUDA 13.5":
					flag("--device", "CUDA0")
				case "ROCm 10.0":
					flag("--device", "ROCm0")
				case "SYCL FP16", "SYCL FP32":
					flag("--device", "SYCL0")
				case "OpenVINO GPU":
					if !slices.Contains(args, "GGML_OPENVINO_DEVICE=GPU") || slices.Contains(args, "--device") {
						t.Fatalf("wrong OpenVINO selection: %q", args)
					}
				}
			}
			if got := e.ModelID("my-model-83"); got != wantID {
				t.Errorf("advertised ID %q, server returns %q", got, wantID)
			}
		})
	}
}

func TestInstallRuntimeBundle(t *testing.T) {
	bin := tar.Header{Name: "app/engine", Mode: 0755, Typeflag: tar.TypeReg}
	dir := t.TempDir()
	if err := unpackBundle(llamaArchive(t, bin,
		tar.Header{Name: "app/lib", Typeflag: tar.TypeDir},
		tar.Header{Name: "app/lib/lib.dylib", Typeflag: tar.TypeSymlink, Linkname: "lib.1.dylib"},
		tar.Header{Name: "app/lib/lib.1.dylib", Typeflag: tar.TypeReg},
	), dir, "app/", "engine"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "lib/lib.dylib")); err != nil || string(data) != "app/lib/lib.1.dylib" {
		t.Fatalf("runtime library: %s, %v", data, err)
	}
	for _, bad := range []tar.Header{
		{Name: "app/../evil", Typeflag: tar.TypeReg},
		{Name: "app/link", Typeflag: tar.TypeSymlink, Linkname: "../evil"},
		{Name: "app/link", Typeflag: tar.TypeLink, Linkname: "engine"},
		{Name: "app/socket", Typeflag: tar.TypeFifo},
		bin,
	} {
		if err := unpackBundle(llamaArchive(t, bin, bad), t.TempDir(), "app/", "engine"); err == nil {
			t.Errorf("accepted unsafe entry %+v", bad)
		}
	}
}

func TestInstallKoboldStandalone(t *testing.T) {
	e := Engine{Name: "KoboldCpp"}
	archive := filepath.Join(t.TempDir(), "download")
	if err := os.WriteFile(archive, []byte("standalone executable"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := e.installBundle(archive, dir); err != nil {
		t.Fatal(err)
	}
	bin := e.Command(dir, "/m.gguf", "m", 8080, 4096)[0]
	if got, err := os.ReadFile(bin); err != nil || string(got) != "standalone executable" {
		t.Fatalf("installed %q: %v", got, err)
	}
	if info, err := os.Stat(bin); err != nil || info.Mode()&0100 == 0 {
		t.Fatalf("server not executable: %v (%v)", info, err)
	}
	if err := e.installBundle(archive, dir); err == nil {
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
	if err := e.installBundle(archive, dir); err != nil {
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
			if err := e.installBundle(llamaArchive(t, server, bad), t.TempDir()); err == nil {
				t.Fatal("accepted unsafe release")
			}
		})
	}
	if err := e.installBundle(llamaArchive(t), t.TempDir()); err == nil {
		t.Fatal("accepted release without server")
	}
}

package market

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
)

func TestImageTransfer(t *testing.T) {
	part := func(s string) imagePart {
		return imagePart{Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(s))), Size: int64(len(s))}
	}
	config, layer := part("config"), part("layer")
	data, _ := json.Marshal(imageManifest{MediaType: "application/vnd.oci.image.manifest.v1+json", Config: config, Layers: []imagePart{layer, layer}})
	wire := string(data) + "configlayer"
	e := imageBuild("vllm/vllm-openai", "test", "amd64", "cuda", int64(len(data)), int64(len(wire)), fmt.Sprintf("%x", sha256.Sum256(data)), config.Digest)
	var buf bytes.Buffer
	if err := e.imageArchive(&buf, strings.NewReader(wire)); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&buf)
	files := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := files[h.Name]; ok {
			t.Fatalf("duplicate layer: %s", h.Name)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		files[h.Name] = string(b)
	}
	var legacy []struct {
		Config           string
		RepoTags, Layers []string
	}
	if err := json.Unmarshal([]byte(files["manifest.json"]), &legacy); err != nil || len(legacy) != 1 || files[legacy[0].Config] != "config" || !slices.Equal(legacy[0].RepoTags, []string{e.imageTag()}) || !slices.Equal(legacy[0].Layers, []string{layer.path(), layer.path()}) || files[layer.path()] != "layer" {
		t.Fatalf("bad Docker load archive: %v", files)
	}
	var index struct{ Manifests []imagePart }
	if json.Unmarshal([]byte(files["index.json"]), &index) != nil || len(index.Manifests) != 1 || files[index.Manifests[0].path()] != string(data) {
		t.Fatal("OCI index lost the verified manifest")
	}
	for _, bad := range []string{wire[:3], "x" + wire[1:], string(data) + "Configlayer", string(data) + "configLayer", wire[:len(wire)-1], wire + "!"} {
		if e.imageArchive(io.Discard, strings.NewReader(bad)) == nil {
			t.Fatal("accepted tampered image")
		}
	}
}

func TestEngineTuning(t *testing.T) {
	f := File{Format: "Safetensors"}
	for _, name := range []string{"vLLM", "SGLang"} {
		t.Run(name, func(t *testing.T) {
			e := Engine{Name: name, Tuning: imageOptions("cuda")}
			for _, invalid := range []Tuning{{Memory: 9}, {Memory: 100}, {Parallel: -1}, {Parallel: 17}, {KVCache: "auto --bad"}, {Quantization: "--trust-remote-code"}} {
				if e.ValidateTuning(invalid, f) == nil {
					t.Errorf("accepted %+v", invalid)
				}
			}
			good := Tuning{Parallel: 2, Memory: 90, Quantization: "awq", KVCache: "fp8_e4m3"}
			if err := e.ValidateTuning(good, f); err != nil {
				t.Fatal(err)
			}
			memory := "--gpu-memory-utilization"
			if name == "SGLang" {
				memory = "--mem-fraction-static"
			}
			want := []string{"--tensor-parallel-size", "2", memory, "0.90", "--quantization", "awq", "--kv-cache-dtype", "fp8_e4m3"}
			if got := e.AppendTuning(nil, good); !slices.Equal(got, want) {
				t.Errorf("unexpected flags: %q", got)
			}
			if e.ValidateTuning(good, File{Format: "MLX"}) == nil {
				t.Error("re-quantized MLX weights")
			}
			for _, backend := range []string{"cpu", "xpu", "rocm"} {
				e.Tuning = imageOptions(backend)
				if e.ValidateTuning(good, f) == nil {
					t.Errorf("accepted CUDA-only settings on %s", backend)
				}
			}
		})
	}
	for _, e := range metalPythonBuilds {
		if e.ValidateTuning(Tuning{Parallel: 2}, f) == nil || e.ValidateTuning(Tuning{KVCache: "fp8_e4m3"}, f) == nil {
			t.Error("accepted unsupported settings on Metal")
		}
	}
}

package market

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMLXPublicSnapshots(t *testing.T) {
	// Hub blobs metadata at these commits, without downloading model weights.
	const smol = "mlx-community/SmolLM2-135M-Instruct-8bit"
	const draft = "incoai/Qwen3.8-27B-DFlash2"
	serveHub(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path == "/api/models" {
			if q.Get("filter") != "mlx" || q.Get("pipeline_tag") != "text-generation" || q.Get("gated") != "false" || q.Get("search") != "SmolLM2 & tiny" {
				t.Errorf("wrong discovery query: %v", q)
			}
			fmt.Fprintf(w, `[{"id":%q},{"id":"org/hidden","private":true},{"id":"org/gated","gated":"auto"}]`, smol)
			return
		}
		if q.Get("blobs") != "true" || !slices.Contains(q["expand[]"], "tags") {
			t.Errorf("missing Hub metadata request: %v", q)
		}
		switch r.URL.Path {
		case "/api/models/" + smol:
			fmt.Fprintf(w, `{"id":%q,"sha":"0f0d9b8218915bc34d401e1a340b8c049d300d5e","tags":["transformers","safetensors","llama","text-generation","mlx"],"siblings":[
				{"rfilename":"README.md","blobId":"1ebbdf6d12c36165f3c291974a8e296562039c3c","size":965},
				{"rfilename":"config.json","blobId":"3fc6789433d2493046392d99ca3fe5249e2d1f90","size":1097},
				{"rfilename":"merges.txt","blobId":"69503b13f727ba3812b6803e97442a6de05ef5eb","size":466391},
				{"rfilename":"model.safetensors","blobId":"660883a59c5fb9e652ee7c2d9772ff5b928e4abd","size":143030401,"lfs":{"sha256":"ec569c771e56424636be99625aba9031abc525a68a5f4ab16d678eca96fef12c","size":143030401}},
				{"rfilename":"model.safetensors.index.json","blobId":"dcae9bf3e7a3071a0229270951adeff679fbe3e6","size":48979},
				{"rfilename":"special_tokens_map.json","blobId":"44719d2e365acac0637fd25a3acf46494ca45940","size":655},
				{"rfilename":"tokenizer.json","blobId":"a7d434dcaa7ae62910bed536fb292282905c9b44","size":3522656},
				{"rfilename":"tokenizer_config.json","blobId":"76b6b266c3d0a53828e0fdd281dd9bb76d0bed78","size":3764},
				{"rfilename":"vocab.json","blobId":"0ad5ecc2035b7031b88afb544ee95e2d49baa484","size":800662}]}`, smol)
		case "/api/models/" + draft:
			fmt.Fprintf(w, `{"id":%q,"sha":"015e795645c74b1a0eeef3b570031fb62e769bc5","tags":["safetensors","dflash2"],"siblings":[
				{"rfilename":"assets/dflash2-figure.png","size":286889},
				{"rfilename":"config.json","blobId":"79279cc5665bced6f3cdaa2095a2ffe819497b2e","size":1239},
				{"rfilename":"model.safetensors","size":3848817896,"lfs":{"sha256":"67fc76d68dc5a9415511a4f394ef744d67510cd20e93b37cc2cc7d28e4bab65c","size":3848817896}}]}`, draft)
		default:
			t.Errorf("unexpected request: %s", r.URL)
		}
	})
	got, err := SearchMLX(t.Context(), " SmolLM2 & tiny ")
	if err != nil || !slices.Equal(got, []Repository{{ID: smol}}) {
		t.Fatalf("search = %+v, %v", got, err)
	}
	for _, tc := range []struct {
		repo, format string
		size         int64
	}{{smol, "MLX", 147874605}, {draft, "DFlash2", 3848819135}} {
		repos, err := SearchMLX(t.Context(), tc.repo)
		if err != nil || !slices.Equal(repos, []Repository{{ID: tc.repo}}) {
			t.Fatalf("exact = %+v, %v", repos, err)
		}
		files, err := FilesMLX(t.Context(), tc.repo)
		if err != nil || len(files) != 1 {
			t.Fatalf("files = %+v, %v", files, err)
		}
		f := files[0]
		if !f.Valid() || f.Repo != tc.repo || f.Format != tc.format || f.Name != filepath.Base(tc.repo) || f.Size != tc.size || f.URL() != "" {
			t.Fatalf("snapshot = %+v", f)
		}
		if tc.repo == draft && f.SHA256 != "9a039014ecb223b912e194ee4a6aa6a13bb4a7fc98bc4e24bfe4b734b468f24c" {
			t.Errorf("unexpected draft manifest: %s", f.SHA256)
		}
		for _, format := range []string{"", "MLX", "DFlash2", "unknown"} {
			other := f
			other.Format = format
			if format != f.Format && other.Valid() {
				t.Errorf("accepted wrong format: %+v", other)
			}
		}
		f.Name = "../" + f.Name
		if f.Valid() {
			t.Errorf("accepted unsafe name: %+v", f)
		}
	}
}

func TestSafetensorsHub(t *testing.T) {
	const repo = "Qwen/Qwen3-0.6B"
	const tags = `"transformers","safetensors","text-generation"`
	serveHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models":
			q := r.URL.Query()
			if !slices.Contains(q["filter"], "safetensors") || !slices.Contains(q["filter"], "transformers") ||
				q.Get("pipeline_tag") != "text-generation" || q.Get("search") != "Qwen3" || !slices.Contains(q["expand[]"], "tags") {
				t.Errorf("unexpected discovery query: %v", q)
			}
			fmt.Fprintf(w, `[{"id":%q,"tags":[%s]},{"id":"org/converted","tags":[%[2]s,"mlx"]},
				{"id":"org/custom","tags":[%[2]s,"custom_code"]},{"id":"org/draft","tags":[%[2]s,"dflash2"]},
				{"id":"org/hidden","tags":[%[2]s],"gated":"manual"},{"id":"org/embed","tags":["transformers","safetensors","feature-extraction"]}]`, repo, tags)
		case "/api/models/" + repo:
			fmt.Fprintf(w, `{"id":%q,"tags":[%s],"sha":"c1899de289a04d12100db370d81485cdf75e47ca","siblings":[
				{"rfilename":"config.json","blobId":"f5c3703b78ae2a478ae15b247e9f855e0ce2107b","size":726},
				{"rfilename":"generation_config.json","blobId":"20a8a9156fc8c3f25295ca067f61fdf120d517c5","size":239},
				{"rfilename":"merges.txt","blobId":"31349551d90c7606f325fe0f11bbb8bd5fa0d7c7","size":1671853},
				{"rfilename":"model.safetensors","size":1503300328,"lfs":{"sha256":"f47f71177f32bcd101b7573ec9171e6a57f4f4d31148d38e382306f42996874b","size":1503300328}},
				{"rfilename":"tokenizer.json","size":11422654,"lfs":{"sha256":"aeb13307a71acd8fe81861d94ad54ab689df773318809eed3cbe794b4492dae4","size":11422654}},
				{"rfilename":"tokenizer_config.json","blobId":"417d038a63fa3de29cfde265caedae14d1a58d92","size":9732},
				{"rfilename":"vocab.json","blobId":"4783fe10ac3adce15ac8f358ef5462739852c569","size":2776833}]}`, repo, tags)
		default:
			t.Errorf("unexpected request: %s", r.URL)
		}
	})
	for _, query := range []string{" Qwen3 ", repo} {
		if got, err := SearchSafetensors(t.Context(), query); err != nil || !slices.Equal(got, []Repository{{ID: repo}}) {
			t.Fatalf("search %q = %+v, %v", query, got, err)
		}
	}
	got, err := FilesSafetensors(t.Context(), repo)
	if err != nil || len(got) != 1 || got[0].Format != "Safetensors" || got[0].Size != 1519182365 || !got[0].Valid() || got[0].URL() != "" {
		t.Fatalf("snapshot = %+v, %v", got, err)
	}
	if mlx, err := FilesMLX(t.Context(), repo); err != nil || len(mlx) != 0 {
		t.Fatalf("Transformers model listed as MLX: %+v, %v", mlx, err)
	}
}

func tinyWeights() []byte {
	header := []byte(`{"weight":{"dtype":"U8","shape":[3],"data_offsets":[0,3]}}`)
	data := binary.LittleEndian.AppendUint64(nil, uint64(len(header)))
	return append(append(data, header...), 1, 2, 3)
}

// Serve synthetic Git and LFS blobs, reversing the Hub listing between calls.
func snapshotHub(t *testing.T, files map[string][]byte, serve func(http.ResponseWriter, string), tags ...string) {
	t.Helper()
	if len(tags) == 0 {
		tags = []string{"mlx"}
	}
	const repo = "open/tiny"
	var siblings []map[string]any
	for name, data := range files {
		item := map[string]any{"rfilename": name, "size": len(data)}
		if strings.HasSuffix(name, ".safetensors") || name == "tokenizer.json" {
			item["lfs"] = map[string]any{"size": len(data), "sha256": fmt.Sprintf("%x", sha256.Sum256(data))}
		} else {
			blob := fmt.Sprintf("blob %d\x00%s", len(data), data)
			item["blobId"] = fmt.Sprintf("%x", sha1.Sum([]byte(blob)))
		}
		siblings = append(siblings, item)
	}
	for _, name := range []string{"custom.py", "../config.json", "pytorch_model.bin", "model.pkl", "bin/run", "unrelated.json", "nested/model.safetensors"} {
		siblings = append(siblings, map[string]any{"rfilename": name, "size": 4, "blobId": hubRevision})
	}
	serveHub(t, func(w http.ResponseWriter, r *http.Request) {
		const api = "/api/models/" + repo
		const resolve = "/" + repo + "/resolve/" + hubRevision + "/"
		switch r.URL.Path {
		case api, api + "/revision/" + hubRevision:
			items := siblings
			if r.URL.Path != api {
				items = slices.Clone(items)
				slices.Reverse(items)
			}
			json.NewEncoder(w).Encode(map[string]any{"id": repo, "sha": hubRevision, "tags": tags, "siblings": items})
		default:
			name, pinned := strings.CutPrefix(r.URL.Path, resolve)
			data, ok := files[name]
			if !pinned || !ok {
				t.Errorf("unsafe or unpinned request: %s", r.URL)
				http.NotFound(w, r)
				return
			}
			if serve != nil {
				serve(w, name)
			} else {
				w.Write(data)
			}
		}
	})
}

func TestSafetensorsReceive(t *testing.T) {
	const index = "model.safetensors.index.json"
	for _, tc := range []struct {
		name, config, weights string
		valid                 bool
	}{
		{"shards", `{}`, `{"weight_map":{"a":"model-00001-of-00002.safetensors","b":"model-00002-of-00002.safetensors"}}`, true},
		{"no index", `{}`, "", false},
		{"incomplete index", `{}`, `{"weight_map":{"a":"model-00001-of-00002.safetensors"}}`, false},
		{"external weights", `{}`, `{"weight_map":{"a":"../model.safetensors"}}`, false},
		{"single", `{}`, "single", true},
		{"dynamic code", `{"auto_map":{"AutoModel":"custom.Model"}}`, "single", false},
		{"trusted code", `{"trust_remote_code":true}`, "single", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string][]byte{"config.json": []byte(tc.config), "tokenizer.json": []byte("{}")}
			if tc.weights == "single" {
				files["model.safetensors"] = tinyWeights()
			} else {
				files["model-00001-of-00002.safetensors"] = tinyWeights()
				files["model-00002-of-00002.safetensors"] = tinyWeights()
				if tc.weights != "" {
					files[index] = []byte(tc.weights)
				}
			}
			snapshotHub(t, files, nil, "transformers", "safetensors", "text-generation")
			got, err := FilesSafetensors(t.Context(), "open/tiny")
			if tc.weights == "" {
				if err != nil || len(got) != 0 {
					t.Fatalf("missing index listed: %v, %v", got, err)
				}
				return
			}
			if err != nil || len(got) != 1 {
				t.Fatalf("listing = %v, %v", got, err)
			}
			f := got[0]
			body, err := StreamSnapshot(t.Context(), f, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			dir := t.TempDir()
			if err := ReceiveSnapshot(dir, body, f); (err == nil) != tc.valid {
				t.Fatalf("received snapshot: %v", err)
			}
			if tc.valid {
				for name, want := range files {
					if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(got, want) {
						t.Errorf("%s = %q, %v", name, got, err)
					}
				}
			}
		})
	}
}

func tinySnapshot(t *testing.T) File {
	t.Helper()
	files, err := FilesMLX(t.Context(), "open/tiny")
	if err != nil || len(files) != 1 {
		t.Fatalf("listing = %+v, %v", files, err)
	}
	return files[0]
}

func TestMLXReceiveShards(t *testing.T) {
	files := map[string][]byte{
		"config.json":                      []byte(`{"model_type":"llama"}`),
		"tokenizer.json":                   []byte(`{"version":"1.0"}`),
		"model-00001-of-00002.safetensors": tinyWeights(),
		"model-00002-of-00002.safetensors": tinyWeights(),
		"model.safetensors.index.json":     []byte(`{"weight_map":{"a":"model-00001-of-00002.safetensors","b":"model-00002-of-00002.safetensors"}}`),
	}
	snapshotHub(t, files, nil)
	f := tinySnapshot(t)
	for _, change := range []func(*File){
		func(f *File) { f.SHA256 = hubDigest },
		func(f *File) { f.Size++ },
	} {
		forged := f
		change(&forged)
		if body, err := StreamSnapshot(t.Context(), forged, nil); err == nil {
			body.Close()
			t.Fatal("accepted forged selection")
		}
	}
	var progress bytes.Buffer
	body, err := StreamSnapshot(t.Context(), f, &progress)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	wire, err := io.ReadAll(body)
	if err != nil || int64(progress.Len()) != f.Size || !bytes.HasSuffix(wire, progress.Bytes()) {
		t.Fatalf("progress = %d, expected %d, error = %v", progress.Len(), f.Size, err)
	}
	dir := t.TempDir()
	if err := ReceiveSnapshot(dir, bytes.NewReader(wire), f); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		path := filepath.Join(dir, name)
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
			t.Errorf("wrong contents of %s: %q, %v", name, got, err)
		}
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 != 0 {
			t.Errorf("unsafe member %s: %v, %v", name, info, err)
		}
	}
	if err := ReceiveSnapshot(dir, bytes.NewReader(wire), f); err == nil {
		t.Error("overwrote existing files")
	}
	bad := func(label string, data []byte) {
		t.Helper()
		if err := ReceiveSnapshot(t.TempDir(), bytes.NewReader(data), f); err == nil {
			t.Errorf("accepted %s", label)
		}
	}
	bad("truncated stream", wire[:len(wire)-1])
	bad("extra payload", append(bytes.Clone(wire), 0))
	bad("oversized header", []byte{255, 255, 255, 255})
	bad("changed manifest", bytes.Replace(wire, []byte("open/tiny"), []byte("evil/tiny"), 1))
	bad("changed Git blob", bytes.Replace(wire, []byte("llama"), []byte("llamA"), 1))
	bad("changed LFS blob", bytes.Replace(wire, []byte("1.0"), []byte("1.1"), 1))
}

func TestMLXRejectUntrustedMembers(t *testing.T) {
	for _, name := range []string{"../out.json", "/abs", "custom.py", "pytorch_model.bin", "model.pkl", "config.json", "nested/tokenizer.json", "source.json"} {
		// A peer can also supply a perfectly matching digest for a bad manifest.
		s := snapshot{Repo: "open/tiny", Revision: hubRevision, Format: "MLX", Members: []member{
			{"config.json", 2, hubRevision}, {"model.safetensors", 3, hubDigest}, {"tokenizer.json", 2, hubRevision}, {name, 1, hubRevision},
		}}
		slices.SortFunc(s.Members, func(a, b member) int { return strings.Compare(a.Name, b.Name) })
		data, _ := json.Marshal(s)
		f := File{Repo: s.Repo, Revision: s.Revision, Name: "tiny", Format: s.Format, Size: 8, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
		wire := append(binary.BigEndian.AppendUint32(nil, uint32(len(data))), data...)
		dir := t.TempDir()
		if err := ReceiveSnapshot(dir, bytes.NewReader(wire), f); err == nil {
			t.Errorf("accepted %q", name)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Errorf("created files before validating %q: %v, %v", name, entries, err)
		}
	}
}

func TestMLXInvalidSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		data      []byte
		unlisted  bool
	}{
		{"missing tokenizer", "tokenizer.json", nil, true},
		{"missing config", "config.json", nil, true},
		{"incomplete shards", "model-00001-of-00002.safetensors", tinyWeights(), true},
		{"pickle as weights", "model.safetensors", []byte("\x80\x04pickle payload"), false},
		{"custom model code", "config.json", []byte(`{"model_file":"../../outside.py"}`), false},
		{"unsafe index", "model.safetensors.index.json", []byte(`{"weight_map":{"a":"../other.safetensors"}}`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string][]byte{"config.json": []byte("{}"), "model.safetensors": tinyWeights(), "tokenizer.json": []byte("{}")}
			if tc.data == nil {
				delete(files, tc.key)
			} else {
				files[tc.key] = tc.data
			}
			snapshotHub(t, files, nil)
			if tc.unlisted {
				if got, err := FilesMLX(t.Context(), "open/tiny"); err != nil || len(got) != 0 {
					t.Fatalf("listing = %v, %v", got, err)
				}
				return
			}
			f := tinySnapshot(t)
			body, err := StreamSnapshot(t.Context(), f, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			if err := ReceiveSnapshot(t.TempDir(), body, f); err == nil {
				t.Fatal("accepted unsafe content")
			}
		})
	}
}

func TestMLXCustomShardsEngramAndLargeSnapshots(t *testing.T) {
	// Real MLX conversions (such as DeepSeek-V4.1 packs for mlx-serve and oMLX)
	// use custom indexed shard names (layer-00-a.safetensors), SSD-offloaded
	// engram/ tables, and total sizes past 256 GiB on 512 GB Macs.
	files := map[string][]byte{
		"config.json":                             []byte(`{"model_type":"deepseek_v41","omlx_deepseek_v41":{"engram_tables":{"l1":{"weight_file":"engram/model-00047-of-00048.safetensors","scale_file":"engram/model-00047-of-00048.safetensors"}}}}`),
		"tokenizer.json":                          []byte(`{"version":"1.0"}`),
		"layer-00-a.safetensors":                  tinyWeights(),
		"layer-00-b.safetensors":                  tinyWeights(),
		"engram/model-00047-of-00048.safetensors": tinyWeights(),
		"model.safetensors.index.json":            []byte(`{"weight_map":{"a":"layer-00-a.safetensors","b":"layer-00-b.safetensors"}}`),
	}
	snapshotHub(t, files, nil)
	f := tinySnapshot(t)
	body, err := StreamSnapshot(t.Context(), f, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	dir := t.TempDir()
	if err := ReceiveSnapshot(dir, body, f); err != nil {
		t.Fatalf("receive custom MLX + engram snapshot: %v", err)
	}
	for name, want := range files {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s = %q, %v", name, got, err)
		}
	}

	// Custom-named MLX shards without model.safetensors.index.json must stay unlisted.
	noIndex := map[string][]byte{
		"config.json":            []byte(`{}`),
		"tokenizer.json":         []byte(`{}`),
		"layer-00-a.safetensors": tinyWeights(),
	}
	snapshotHub(t, noIndex, nil)
	if got, err := FilesMLX(t.Context(), "open/tiny"); err != nil || len(got) != 0 {
		t.Fatalf("expected unindexed custom shards to be unlisted, got %+v, %v", got, err)
	}

	// Large (>256 GiB, <=1 TiB) snapshot metadata must validate cleanly.
	s := snapshot{
		Repo:     "ddalcu/DeepSeek-V4.1-Flash-1214-MLX-Serve-Lossless",
		Revision: hubRevision,
		Format:   "MLX",
		Members: []member{
			{"config.json", 49227, hubRevision},
			{"engram/model-00047-of-00048.safetensors", 101535150936, hubDigest},
			{"engram/model-00048-of-00048.safetensors", 101537926640, hubDigest},
			{"model-00001-of-00002.safetensors", 154500000000, hubDigest},
			{"model-00002-of-00002.safetensors", 154500000000, hubDigest},
			{"model.safetensors.index.json", 155242, hubRevision},
			{"tokenizer.json", 6367257, hubRevision},
		},
	}
	large, raw := s.describe()
	if !large.Valid() || len(raw) == 0 || large.Size <= 256<<30 {
		t.Fatalf("477 GiB MLX snapshot rejected: %+v", large)
	}
}

func TestMLXStreamLimitsAndCancellation(t *testing.T) {
	for _, response := range []string{"{", "{}extra", "cancel"} {
		t.Run(response, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			files := map[string][]byte{"config.json": []byte("{}"), "model.safetensors": tinyWeights(), "tokenizer.json": []byte("{}")}
			snapshotHub(t, files, func(w http.ResponseWriter, name string) {
				if name != "config.json" {
					t.Errorf("started next member after bad response: %s", name)
				}
				if response == "cancel" {
					cancel()
				} else {
					io.WriteString(w, response)
				}
			})
			body, err := StreamSnapshot(ctx, tinySnapshot(t), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			_, err = io.Copy(io.Discard, body)
			if err == nil || response == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatalf("stream returned %v", err)
			}
		})
	}
}

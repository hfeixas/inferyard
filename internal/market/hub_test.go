package market

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const (
	hubRevision = "99dd1a73db5a37100bd4ae633f4cfce6560e1567"
	hubDigest   = "047bf46455a544931cff6fef14d7910154c56afbc23ab1c5e56a72e69912c04b"
)

// Route only the socket to the fixture, leaving the original URLs and the
// actual client's redirect policy in place.
type hubFixture struct{ *httptest.Server }

func (s hubFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Host = req.URL.Host
	r.URL.Host = s.Listener.Addr().String()
	return s.Client().Transport.RoundTrip(r)
}

func serveHub(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" {
			t.Errorf("unexpected request method or credentials for %s", r.Host)
		}
		handler(w, r)
	}))
	previous := downloadClient.Transport
	downloadClient.Transport = hubFixture{server}
	t.Cleanup(func() {
		downloadClient.Transport = previous
		server.Close()
	})
}

func TestHubSearch(t *testing.T) {
	const search = "qwen + llama&gated=true#?"
	serveHub(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Host != "huggingface.co" || r.URL.Path != "/api/models" || q.Get("filter") != "gguf" || q.Get("gated") != "false" || q.Get("sort") != "downloads" || q.Get("direction") != "-1" {
			t.Errorf("wrong discovery request: %s %s", r.Host, r.URL)
		}
		if q.Has("search") {
			if q.Get("search") != search || len(q["gated"]) != 1 {
				t.Errorf("search text changed the query: %v", q)
			}
			io.WriteString(w, `[]`)
			return
		}
		io.WriteString(w, `[
			{"id":"open/first","downloads":4400000000,"likes":91,"gated":false},
			{"id":"bad/../name"},{"id":"org/hidden","private":true},
			{"id":"org/disabled","disabled":true},{"id":"org/approval","gated":"manual"},
			{"id":"org/terms","gated":"auto"},{"id":"open/second","gated":false}
		]`)
	})
	popular, err := Search(t.Context(), "  ")
	want := []Repository{{ID: "open/first", Downloads: 4400000000, Likes: 91}, {ID: "open/second"}}
	if err != nil || !slices.Equal(popular, want) {
		t.Fatalf("popular = %+v, %v", popular, err)
	}
	results, err := Search(t.Context(), " "+search+" ")
	if err != nil || results == nil || len(results) != 0 {
		t.Fatalf("no matches = %#v, %v", results, err)
	}
}

func TestHubExactRepositoryAndFiles(t *testing.T) {
	serveHub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/models/ggml-org/tiny-llamas" || r.URL.Query().Get("blobs") != "true" {
			t.Errorf("expected exact model lookup with LFS metadata; got %s", r.URL)
		}
		fmt.Fprintf(w, `{"id":"ggml-org/tiny-llamas","downloads":38932,"likes":4,"sha":"%s","gated":false,"siblings":[
			{"rfilename":"subdir/stories15M-q4_0.gguf","size":19077344,"lfs":{"sha256":"6151b1929d7f5aa3385d9ddef3393e55587c0a55de661562322bc51dfda93a04","size":19077344}},
			{"rfilename":"stories260K.gguf","size":1185376,"lfs":{"sha256":"%s","size":1185376}},
			{"rfilename":"README.md","size":12},
			{"rfilename":"pointer.gguf","blobId":"%[2]s","size":42},
			{"rfilename":"corrupt.gguf","size":42,"lfs":{"sha256":"%[2]s","size":84}},
			{"rfilename":"mmproj-f16.gguf","lfs":{"size":5,"sha256":"%[2]s"}},
			{"rfilename":"model-00001-of-00003.gguf","lfs":{"size":5,"sha256":"%[2]s"}}
		]}`, hubRevision, hubDigest)
	})
	const repo = "ggml-org/tiny-llamas"
	results, err := Search(t.Context(), repo)
	if err != nil || !slices.Equal(results, []Repository{{ID: repo, Downloads: 38932, Likes: 4}}) {
		t.Fatalf("exact search = %#v, %v", results, err)
	}
	files, err := Files(t.Context(), repo)
	want := File{Repo: repo, Name: "stories260K.gguf", Revision: hubRevision, SHA256: hubDigest, Size: 1185376}
	if err != nil || len(files) != 2 || files[0] != want {
		t.Fatalf("files = %#v, %v", files, err)
	}
	if got := files[1].URL(); got != "https://huggingface.co/ggml-org/tiny-llamas/resolve/"+hubRevision+"/subdir/stories15M-q4_0.gguf" {
		t.Fatalf("unpinned or invalid URL: %s", got)
	}
}

func TestHubFileValidation(t *testing.T) {
	base := File{Repo: "org/Qwen2.5-GGUF", Revision: hubRevision, Name: "Q4_K_M/model-v2.5.GGUF", SHA256: hubDigest, Size: 1 << 33}
	if !base.Valid() {
		t.Fatal("valid descriptor rejected")
	}
	reject := func(f File) {
		t.Helper()
		if f.Valid() || f.URL() != "" {
			t.Errorf("accepted invalid descriptor: %+v", f)
		}
	}
	for _, name := range []string{"", ".gguf", "../a.gguf", "/absolute.gguf", "empty//a.gguf", `a\b.gguf`, "./a.gguf", "a/../b.gguf", "a%2Fb.gguf", "a?b.gguf", "a#b.gguf", "-opt.gguf", "a.bin", "a\nb.gguf", "model-00002-of-00002.gguf", "mmproj/model.gguf", "a-MM_PROJ-f16.gguf", "Vision-Projector.gguf"} {
		f := base
		f.Name = name
		reject(f)
	}
	for _, repo := range []string{"org", "a/", "../b", "a/b/c", "a/.git", "a/b--c", "a/a..b", "user@evil.org/x", "a/b?c", "a/b#v", "a/b%2fc"} {
		f := base
		f.Repo = repo
		reject(f)
	}
	for _, size := range []int64{-1, 0, maxModelSize + 1} {
		f := base
		f.Size = size
		reject(f)
	}
	for _, rev := range []string{"main", "v1", hubRevision[:39], hubRevision + "0", "z" + hubRevision[1:]} {
		f := base
		f.Revision = rev
		reject(f)
	}
	for _, digest := range []string{"", hubDigest[:63], hubDigest + "0", "/" + hubDigest[1:]} {
		f := base
		f.SHA256 = digest
		reject(f)
	}
}

func TestHubUnusableMetadata(t *testing.T) {
	serveHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/org/gated":
			fmt.Fprintf(w, `{"id":"org/gated","sha":"%s","gated":"auto"}`, hubRevision)
		case "/api/models/org/mismatch":
			fmt.Fprintf(w, `{"id":"org/other","sha":"%s"}`, hubRevision)
		case "/api/models/org/mutable":
			io.WriteString(w, `{"id":"org/mutable","sha":"main"}`)
		case "/api/models/org/broken":
			io.WriteString(w, `{"id":"org/broken"`)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	})
	for _, repo := range []string{"org/../escape", "org/gated", "org/mismatch", "org/mutable", "org/broken"} {
		if files, err := Files(t.Context(), repo); err == nil {
			t.Errorf("accepted %s: %v", repo, files)
		}
	}
}

func TestHubDownloadRedirects(t *testing.T) {
	serveHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "huggingface.co":
			http.Redirect(w, r, "https://cas-bridge.xethub.hf.co/object?token=secret", http.StatusFound)
		case "cas-bridge.xethub.hf.co":
			http.Redirect(w, r, "https://us.aws.cdn.hf.co/bytes?signature=secret", http.StatusTemporaryRedirect)
		case "github.com":
			http.Redirect(w, r, "https://release-assets.githubusercontent.com/bytes?signature=secret", http.StatusFound)
		case "us.aws.cdn.hf.co", "release-assets.githubusercontent.com":
			if r.URL.Query().Get("signature") != "secret" {
				t.Error("lost CDN signature")
			}
			io.WriteString(w, "artifact")
		default:
			t.Errorf("unexpected host: %s", r.Host)
		}
	})
	for _, address := range []string{"https://huggingface.co/org/repo/resolve/commit/file.gguf", "https://github.com/org/project/releases/download/v1/engine"} {
		body, err := Download(t.Context(), address)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(body)
		body.Close()
		if err != nil || string(data) != "artifact" {
			t.Errorf("download = %q, %v", data, err)
		}
	}
}

func TestHubDownloadRejectsUnsafeRequests(t *testing.T) {
	serveHub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "huggingface.co" {
			t.Errorf("contacted untrusted host %s", r.Host)
		}
		switch r.URL.Path {
		case "/private":
			http.Redirect(w, r, "https://127.0.0.1/?secret", http.StatusFound)
		case "/downgrade":
			http.Redirect(w, r, "http://huggingface.co/?secret", http.StatusFound)
		case "/creds":
			http.Redirect(w, r, "https://user:secret@us.aws.cdn.hf.co/", http.StatusFound)
		case "/malformed":
			w.Header().Set("Location", "https://us.aws.cdn.hf.co/%zz?secret")
			w.WriteHeader(http.StatusFound)
		case "/rate":
			http.Error(w, "secret", http.StatusTooManyRequests)
		default:
			t.Errorf("unsafe request reached network: %s", r.URL.Path)
		}
	})
	for _, address := range []string{"http://huggingface.co/", "https://user:secret@github.com/", "https://huggingface.co.evil/", "https://github.com:8443/", "https://huggingface.co/private", "https://huggingface.co/downgrade", "https://huggingface.co/creds", "https://huggingface.co/malformed", "https://huggingface.co/rate?secret"} {
		body, err := Download(t.Context(), address)
		if err == nil {
			body.Close()
			t.Errorf("accepted %s", address)
		} else if strings.Contains(err.Error(), "secret") || (strings.Contains(address, "/rate") && !strings.Contains(err.Error(), "429")) {
			t.Errorf("unsafe or unhelpful error: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Download(ctx, "https://github.com/"); !errors.Is(err, context.Canceled) {
		t.Errorf("lost cancellation: %v", err)
	}
}

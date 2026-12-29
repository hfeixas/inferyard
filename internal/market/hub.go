package market

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Repository is a public model on the Hugging Face Hub.
type Repository struct {
	ID        string `json:"id"`
	Downloads int64  `json:"downloads"`
	Likes     int64  `json:"likes"`
}

// File identifies a GGUF by relative name and LFS hash, or a complete model
// snapshot by repository basename and manifest hash. Size excludes framing.
type File struct {
	Repo     string `json:"repo"`
	Name     string `json:"name"`
	Revision string `json:"revision"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Format   string `json:"format,omitempty"`
}

const maxModelSize = 1 << 40 // 1 TiB covers 512 GB+ unified-memory and SSD-offloaded checkpoints

var (
	repoPart   = regexp.MustCompile(`^\w[\w.-]{0,95}$`)
	filePart   = regexp.MustCompile(`^\w[\w.+-]*$`)
	commitID   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	contentSHA = regexp.MustCompile(`^[0-9a-f]{64}$`)
	notWeights = regexp.MustCompile(`(?i)mm[-_.]?proj|projector|\d+[-_.]?of[-_.]?\d+`)
)

func validRepo(repo string) bool {
	owner, name, _ := strings.Cut(repo, "/")
	for _, part := range [...]string{owner, name} {
		if !repoPart.MatchString(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, "-") ||
			strings.Contains(part, "..") || strings.Contains(part, "--") || strings.HasSuffix(part, ".git") {
			return false
		}
	}
	return true
}

func singleGGUF(name string) bool {
	const ext = ".gguf"
	if len(name) > 1024 || len(name) <= len(ext) || !strings.EqualFold(name[len(name)-len(ext):], ext) ||
		strings.Contains(name, "..") || notWeights.MatchString(name) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if len(part) > 255 || !filePart.MatchString(part) {
			return false
		}
	}
	return true
}

// Valid checks the complete descriptor, including when it came over the tunnel.
func (f File) Valid() bool {
	if f.Size <= 0 || f.Size > maxModelSize || !validRepo(f.Repo) ||
		!commitID.MatchString(f.Revision) || !contentSHA.MatchString(f.SHA256) {
		return false
	}
	switch f.Format {
	case "":
		return singleGGUF(f.Name)
	case "MLX", "DFlash2", "Safetensors":
		_, name, _ := strings.Cut(f.Repo, "/")
		return f.Name == name && (f.Format == "DFlash2") == draftRepo(f.Repo)
	}
	return false
}

// URL resolves a single GGUF. Snapshots have no single download URL.
func (f File) URL() string {
	if f.Format != "" || !f.Valid() {
		return ""
	}
	return "https://huggingface.co/" + f.Repo + "/resolve/" + f.Revision + "/" + f.Name
}

const (
	hubAPI    = "https://huggingface.co/api/models"
	hubFields = "expand[]=downloads&expand[]=likes&expand[]=private&expand[]=disabled&expand[]=gated"
)

type hubModel struct {
	Repository
	Private  bool
	Disabled bool
	Gated    json.RawMessage // false, "manual" or "auto"
	Revision string          `json:"sha"`
	Tags     []string
	Siblings []struct {
		Name   string `json:"rfilename"`
		BlobID string `json:"blobId"`
		Size   int64
		LFS    *struct {
			SHA256 string
			Size   int64
		}
	}
}

func (m *hubModel) public() bool {
	return !m.Private && !m.Disabled && (len(m.Gated) == 0 || string(m.Gated) == "false")
}

// Search lists popular public GGUFs, optionally filtered by text. An exact
// owner/name bypasses the ranked search so even an unlisted match can be found.
func Search(ctx context.Context, query string) ([]Repository, error) {
	query = strings.TrimSpace(query)
	if strings.Contains(query, "/") {
		model, err := lookup(ctx, query)
		if err != nil {
			return nil, err
		}
		for _, file := range model.Siblings {
			if singleGGUF(file.Name) {
				return []Repository{model.Repository}, nil
			}
		}
		return []Repository{}, nil
	}
	return searchHub(ctx, query, "GGUF")
}

func searchHub(ctx context.Context, query, format string) ([]Repository, error) {
	filter := "gguf"
	switch format {
	case "MLX":
		filter = "mlx&pipeline_tag=text-generation"
	case "Safetensors":
		filter = "transformers&filter=safetensors&pipeline_tag=text-generation&expand[]=tags"
	}
	address := hubAPI + "?filter=" + filter + "&gated=false&sort=downloads&direction=-1&limit=30&" + hubFields
	if query != "" {
		address += "&search=" + url.QueryEscape(query)
	}
	var models []hubModel
	if err := hubJSON(ctx, address, &models); err != nil {
		return nil, err
	}
	repos := make([]Repository, 0, len(models))
	for i := range models {
		if format == "Safetensors" && models[i].snapshotFormat() != format {
			continue
		}
		if models[i].public() && validRepo(models[i].ID) {
			repos = append(repos, models[i].Repository)
		}
	}
	return repos, nil
}

func lookup(ctx context.Context, repo string) (*hubModel, error) {
	return lookupRevision(ctx, repo, "")
}

func lookupRevision(ctx context.Context, repo, revision string) (*hubModel, error) {
	if !validRepo(repo) {
		return nil, errors.New("use a Hugging Face repository name like ggml-org/tiny-llamas")
	}
	address := hubAPI + "/" + repo
	if revision != "" {
		if !commitID.MatchString(revision) {
			return nil, errors.New("expected a Hugging Face commit ID")
		}
		address += "/revision/" + revision
	}
	address += "?blobs=true&expand[]=sha&expand[]=siblings&expand[]=tags&" + hubFields
	var model hubModel
	if err := hubJSON(ctx, address, &model); err != nil {
		return nil, err
	}
	if !model.public() {
		return nil, errors.New("choose a public Hugging Face model that does not require approval or sign-in")
	}
	if !validRepo(model.ID) || !strings.EqualFold(model.ID, repo) || !commitID.MatchString(model.Revision) ||
		(revision != "" && model.Revision != revision) {
		return nil, errors.New("Hugging Face did not return a matching repository and commit")
	}
	return &model, nil
}

// Files lists standalone GGUF weights, smallest first. Never substitute a Git
// pointer hash for the SHA-256 of the bytes that will actually be downloaded.
func Files(ctx context.Context, repo string) ([]File, error) {
	model, err := lookup(ctx, repo)
	if err != nil {
		return nil, err
	}
	files := []File{}
	for _, item := range model.Siblings {
		if item.LFS == nil {
			continue
		}
		f := File{Repo: model.ID, Name: item.Name, Revision: model.Revision, SHA256: item.LFS.SHA256, Size: item.Size}
		if f.Size == 0 {
			f.Size = item.LFS.Size
		}
		if (item.LFS.Size == 0 || item.LFS.Size == f.Size) && f.Valid() {
			files = append(files, f)
		}
	}
	slices.SortFunc(files, func(a, b File) int {
		if a.Size == b.Size {
			return strings.Compare(a.Name, b.Name)
		}
		return cmp.Compare(a.Size, b.Size)
	})
	return files, nil
}

func hubJSON(ctx context.Context, address string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	body, err := Download(ctx, address)
	if err != nil {
		return err
	}
	defer body.Close()
	data := &io.LimitedReader{R: body, N: 8<<20 + 1}
	dec := json.NewDecoder(data)
	var extra json.RawMessage
	if err := dec.Decode(out); err != nil || dec.Decode(&extra) != io.EOF || data.N == 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("Hugging Face returned invalid or oversized model metadata")
	}
	return nil
}

var errRedirect = errors.New("refused an unsafe or repeated artifact redirect")

var downloadClient = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// A redirect can carry a short-lived signature. Do not forward it as
		// a Referer even to another trusted storage host.
		req.Header.Del("Referer")
		u := req.URL
		if len(via) >= 10 || u.Scheme != "https" || u.User != nil {
			return errRedirect
		}
		if u.Host == via[0].URL.Host {
			return nil
		}
		switch via[0].URL.Host {
		case "huggingface.co":
			switch u.Host {
			case "cas-bridge.xethub.hf.co", "cdn-lfs.huggingface.co", "cdn-lfs.hf.co", "cdn-lfs-us-1.hf.co", "cdn-lfs-eu-1.hf.co":
				return nil
			}
			if strings.HasSuffix(u.Host, ".cdn.hf.co") {
				return nil
			}
		case "github.com":
			switch u.Host {
			case "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
				return nil
			}
		}
		return errRedirect
	},
}

// Download streams an anonymous request from the Hub or an official GitHub
// release. The caller owns cancellation, byte limits, verification and Close.
func Download(ctx context.Context, address string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.User != nil ||
		(req.URL.Host != "huggingface.co" && req.URL.Host != "github.com" && req.URL.Host != "codeload.github.com") {
		return nil, errors.New("expected an HTTPS download from Hugging Face or GitHub")
	}
	resp, err := downloadClient.Do(req)
	if err != nil {
		// net/http wraps errors with the full (possibly signed) redirect URL.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, errRedirect) {
			return nil, errRedirect
		}
		return nil, fmt.Errorf("could not reach %s or its download service; check the gateway's network connection", req.URL.Host)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		detail := http.StatusText(resp.StatusCode)
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			detail = "not found or not public; check the name and access requirements"
		case http.StatusTooManyRequests:
			detail = "rate limited; try again later"
		}
		return nil, fmt.Errorf("%s: HTTP %d (%s)", req.URL.Host, resp.StatusCode, detail)
	}
	return resp.Body, nil
}

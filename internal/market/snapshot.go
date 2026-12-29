package market

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The wire format is a big-endian uint32 length, the canonical JSON manifest,
// then exactly Size bytes per member in manifest order. No archive paths,
// permissions or links are interpreted. Only payload bytes count as progress.
const (
	maxManifest = 128 << 10
	maxMembers  = 512
)

type snapshot struct {
	Repo     string   `json:"repo"`
	Revision string   `json:"revision"`
	Format   string   `json:"format"`
	Members  []member `json:"members"`
}

type member struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"` // 40 hex (Git blob ID) or 64 hex (LFS SHA-256)
}

func draftRepo(repo string) bool {
	owner, name, _ := strings.Cut(repo, "/")
	return strings.EqualFold(owner, "incoai") && strings.HasSuffix(strings.ToLower(name), "-dflash2")
}

// MLX conversions can inherit all the original Transformers tags.
func (m *hubModel) snapshotFormat() string {
	switch {
	case draftRepo(m.ID):
		return "DFlash2"
	case slices.Contains(m.Tags, "mlx"):
		return "MLX"
	case slices.Contains(m.Tags, "transformers") && slices.Contains(m.Tags, "safetensors") &&
		slices.Contains(m.Tags, "text-generation") && !slices.Contains(m.Tags, "dflash2") && !slices.Contains(m.Tags, "custom_code"):
		return "Safetensors"
	}
	return ""
}

// SearchMLX lists public MLX language models. Exact lookups also accept
// DFlash2 draft models, which use their target model's tokenizer.
func SearchMLX(ctx context.Context, query string) ([]Repository, error) {
	return searchSnapshots(ctx, query, "MLX")
}

// SearchSafetensors lists public Transformers text-generation models.
func SearchSafetensors(ctx context.Context, query string) ([]Repository, error) {
	return searchSnapshots(ctx, query, "Safetensors")
}

func searchSnapshots(ctx context.Context, query, format string) ([]Repository, error) {
	query = strings.TrimSpace(query)
	if !strings.Contains(query, "/") {
		return searchHub(ctx, query, format)
	}
	m, f, err := lookupSnapshot(ctx, query, format)
	if err != nil {
		return nil, err
	}
	if f.Format == "" {
		return []Repository{}, nil
	}
	return []Repository{m.Repository}, nil
}

// FilesMLX offers the complete snapshot, never individual shards.
func FilesMLX(ctx context.Context, repo string) ([]File, error) {
	return snapshotFiles(ctx, repo, "MLX")
}

// FilesSafetensors offers a complete Transformers snapshot.
func FilesSafetensors(ctx context.Context, repo string) ([]File, error) {
	return snapshotFiles(ctx, repo, "Safetensors")
}

func snapshotFiles(ctx context.Context, repo, format string) ([]File, error) {
	_, f, err := lookupSnapshot(ctx, repo, format)
	if err != nil {
		return nil, err
	}
	if f.Format == "" {
		return []File{}, nil
	}
	return []File{f}, nil
}

func lookupSnapshot(ctx context.Context, repo, format string) (*hubModel, File, error) {
	m, err := lookup(ctx, repo)
	if err != nil {
		return nil, File{}, err
	}
	s := m.snapshot()
	if s.Format != format && !(format == "MLX" && s.Format == "DFlash2") {
		return m, File{}, nil
	}
	f, _ := s.describe()
	return m, f, nil
}

var (
	shardName     = regexp.MustCompile(`^model-(\d{5})-of-(\d{5})\.safetensors$`)
	mlxWeightName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}\.safetensors$`)
)

func (s snapshot) allows(name string) bool {
	if name == "config.json" || name == "model.safetensors" {
		return true
	}
	if s.Format == "DFlash2" {
		return false
	}
	switch name {
	case "model.safetensors.index.json", "generation_config.json", "quantization_config.json", "engram_config.json",
		"tokenizer.json", "tokenizer.model", "tokenizer_config.json", "special_tokens_map.json", "added_tokens.json",
		"vocab.json", "merges.txt", "chat_template.jinja", "processor_config.json", "preprocessor_config.json",
		"video_preprocessor_config.json":
		return true
	}
	if shardName.MatchString(name) {
		return true
	}
	if s.Format == "MLX" {
		if sub, ok := strings.CutPrefix(name, "engram/"); ok {
			return mlxWeightName.MatchString(sub)
		}
		return mlxWeightName.MatchString(name)
	}
	return false
}

func (s snapshot) hasCustomShards() bool {
	for _, m := range s.Members {
		if strings.HasSuffix(m.Name, ".safetensors") && !strings.HasPrefix(m.Name, "engram/") &&
			m.Name != "model.safetensors" && !shardName.MatchString(m.Name) {
			return true
		}
	}
	return false
}

func (m *hubModel) snapshot() snapshot {
	s := snapshot{Repo: m.ID, Revision: m.Revision, Format: m.snapshotFormat()}
	if s.Format == "" {
		return snapshot{}
	}
	for _, item := range m.Siblings {
		if !s.allows(item.Name) {
			continue
		}
		part := member{item.Name, item.Size, item.BlobID}
		if item.LFS != nil {
			if part.Size == 0 {
				part.Size = item.LFS.Size
			}
			if !contentSHA.MatchString(item.LFS.SHA256) || item.LFS.Size != part.Size {
				return snapshot{}
			}
			part.Digest = item.LFS.SHA256
		} else if !commitID.MatchString(part.Digest) {
			return snapshot{}
		}
		s.Members = append(s.Members, part)
	}
	slices.SortFunc(s.Members, func(a, b member) int { return strings.Compare(a.Name, b.Name) })
	return s
}

// Both ends validate the same canonical, strictly ordered manifest. Size caps
// apply before addition, including to descriptors supplied by a peer.
func (s snapshot) describe() (File, []byte) {
	if len(s.Members) > maxMembers {
		return File{}, nil
	}
	_, name, _ := strings.Cut(s.Repo, "/")
	f := File{Repo: s.Repo, Name: name, Revision: s.Revision, Format: s.Format}
	var previous string
	var config, tokenizer, vocab, merges, single, index bool
	var shards, total, customShards int
	for _, part := range s.Members {
		if part.Name <= previous || !s.allows(part.Name) || part.Size <= 0 || part.Size > maxModelSize-f.Size {
			return File{}, nil
		}
		previous = part.Name
		f.Size += part.Size
		if strings.HasSuffix(part.Name, ".safetensors") {
			if !contentSHA.MatchString(part.Digest) {
				return File{}, nil
			}
			if strings.HasPrefix(part.Name, "engram/") {
				continue
			}
			if part.Name == "model.safetensors" {
				single = true
				continue
			}
			if match := shardName.FindStringSubmatch(part.Name); match != nil {
				n, _ := strconv.Atoi(match[1])
				count, _ := strconv.Atoi(match[2])
				shards++
				if n != shards || (shards > 1 && count != total) {
					return File{}, nil
				}
				total = count
				continue
			}
			customShards++
			continue
		}
		if part.Size > 64<<20 || (!commitID.MatchString(part.Digest) && !contentSHA.MatchString(part.Digest)) {
			return File{}, nil
		}
		if part.Size > 8<<20 && strings.HasSuffix(part.Name, "config.json") {
			return File{}, nil
		}
		if part.Size > 32<<20 && part.Name == "model.safetensors.index.json" {
			return File{}, nil
		}
		switch part.Name {
		case "config.json":
			config = true
		case "model.safetensors.index.json":
			index = true
		case "tokenizer.json", "tokenizer.model":
			tokenizer = true
		case "vocab.json":
			vocab = true
		case "merges.txt":
			merges = true
		}
	}
	hasTokenizer := tokenizer || (vocab && merges)
	completeWeights := (single && shards == 0 && customShards == 0) ||
		(!single && shards > 0 && shards == total && customShards == 0) ||
		(s.Format == "MLX" && !single && customShards > 0 && (shards == 0 || shards == total) && index)
	if !config || !completeWeights || (s.Format != "DFlash2" && !hasTokenizer) ||
		(s.Format == "Safetensors" && shards > 0 && !index) {
		return File{}, nil
	}
	data, _ := json.Marshal(s)
	if len(data) > maxManifest {
		return File{}, nil
	}
	f.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	if !f.Valid() {
		return File{}, nil
	}
	return f, data
}

type snapshotStream struct {
	*io.PipeReader
	cancel context.CancelFunc
	done   <-chan struct{}
}

func (s snapshotStream) Close() error {
	s.cancel() // interrupt an in-flight Hub read, not just a blocked pipe write
	err := s.PipeReader.Close()
	<-s.done
	return err
}

// StreamSnapshot checks the user's choice against the pinned Hub revision before
// downloading any files. The caller must close the stream. Progress may be nil.
func StreamSnapshot(ctx context.Context, f File, progress io.Writer) (io.ReadCloser, error) {
	if f.Format == "" || !f.Valid() {
		return nil, errors.New("choose a valid model snapshot")
	}
	model, err := lookupRevision(ctx, f.Repo, f.Revision)
	if err != nil {
		return nil, err
	}
	s := model.snapshot()
	got, data := s.describe()
	if got != f {
		return nil, errors.New("snapshot does not match the selected Hugging Face revision")
	}
	ctx, cancel := context.WithCancel(ctx)
	r, w := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		stop := context.AfterFunc(ctx, func() { w.CloseWithError(ctx.Err()) })
		defer stop()
		err := s.write(ctx, w, data, progress)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		w.CloseWithError(err)
	}()
	return snapshotStream{r, cancel, done}, nil
}

func (s snapshot) write(ctx context.Context, dst io.Writer, data []byte, progress io.Writer) error {
	if err := binary.Write(dst, binary.BigEndian, uint32(len(data))); err != nil {
		return err
	}
	if _, err := dst.Write(data); err != nil {
		return err
	}
	if progress != nil {
		dst = io.MultiWriter(dst, progress)
	}
	base := "https://huggingface.co/" + s.Repo + "/resolve/" + s.Revision + "/"
	buf := make([]byte, 64<<10)
	for _, part := range s.Members {
		body, err := Download(ctx, base+part.Name)
		if err != nil {
			return fmt.Errorf("downloading %s: %w", part.Name, err)
		}
		n, err := io.CopyBuffer(dst, io.LimitReader(body, part.Size), buf)
		if err == nil && n != part.Size {
			err = io.ErrUnexpectedEOF
		}
		if err == nil {
			err = expectEnd(body)
		}
		body.Close()
		if err != nil {
			return fmt.Errorf("downloading %s: %w", part.Name, err)
		}
	}
	return nil
}

func expectEnd(src io.Reader) error {
	var one [1]byte
	_, err := io.ReadFull(src, one[:])
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("unexpected data after the declared size")
}

// ReceiveSnapshot verifies the manifest before creating files in the caller's empty
// staging directory. As with Receive, the caller discards the stage on failure.
func ReceiveSnapshot(dir string, src io.Reader, f File) error {
	var size uint32
	if f.Format == "" || !f.Valid() || binary.Read(src, binary.BigEndian, &size) != nil || size == 0 || size > maxManifest {
		return errors.New("invalid model snapshot header")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(src, data); err != nil {
		return err
	}
	var s snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return errors.New("invalid model snapshot manifest")
	}
	if got, canonical := s.describe(); got != f || !bytes.Equal(data, canonical) {
		return errors.New("snapshot manifest does not match the selected model")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("snapshot staging path is not a directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("snapshot staging directory is not empty")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	buf := make([]byte, 64<<10)
	for _, part := range s.Members {
		if subDir, _, ok := strings.Cut(part.Name, "/"); ok {
			if err := root.MkdirAll(subDir, 0700); err != nil {
				return err
			}
		}
		file, err := root.OpenFile(part.Name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		err = s.receiveMember(file, src, part, buf)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return fmt.Errorf("receiving %s: %w", part.Name, err)
		}
	}
	return expectEnd(src)
}

func (s snapshot) receiveMember(file *os.File, src io.Reader, part member, buf []byte) error {
	var h hash.Hash
	if len(part.Digest) == 40 {
		// Non-LFS Hub metadata identifies a Git object, not the raw bytes.
		h = sha1.New()
		fmt.Fprintf(h, "blob %d\x00", part.Size)
	} else {
		h = sha256.New()
	}
	n, err := io.CopyBuffer(io.MultiWriter(file, h), io.LimitReader(src, part.Size), buf)
	if err != nil {
		return err
	}
	if n != part.Size {
		return io.ErrUnexpectedEOF
	}
	if hex.EncodeToString(h.Sum(nil)) != part.Digest {
		return errors.New("content hash mismatch")
	}
	if strings.HasSuffix(part.Name, ".safetensors") {
		var length [8]byte
		if _, err := file.ReadAt(length[:], 0); err != nil {
			return err
		}
		size := binary.LittleEndian.Uint64(length[:])
		if size < 2 || size > 16<<20 || size >= uint64(n-8) {
			return errors.New("invalid safetensors header size")
		}
		header := slices.Grow(buf[:0], int(size))[:size]
		if _, err := file.ReadAt(header, 8); err != nil {
			return err
		}
		if header[0] != '{' || !json.Valid(header) {
			return errors.New("invalid safetensors header")
		}
	}
	if strings.HasSuffix(part.Name, "config.json") || part.Name == "model.safetensors.index.json" {
		var config struct {
			ModelFile       *string           `json:"model_file"`
			TrustRemoteCode bool              `json:"trust_remote_code"`
			AutoMap         json.RawMessage   `json:"auto_map"`
			WeightMap       map[string]string `json:"weight_map"`
			OMLXDeepSeekV41 *struct {
				EngramTables map[string]struct {
					WeightFile string `json:"weight_file"`
					ScaleFile  string `json:"scale_file"`
				} `json:"engram_tables"`
			} `json:"omlx_deepseek_v41"`
		}
		data := slices.Grow(buf[:0], int(n))[:n]
		if _, err := file.ReadAt(data, 0); err != nil {
			return err
		}
		if err := json.Unmarshal(data, &config); err != nil || config.ModelFile != nil || config.TrustRemoteCode ||
			(s.Format == "Safetensors" && config.AutoMap != nil) {
			return errors.New("invalid configuration or custom code requested")
		}
		if config.OMLXDeepSeekV41 != nil {
			for _, entry := range config.OMLXDeepSeekV41.EngramTables {
				for _, ef := range []string{entry.WeightFile, entry.ScaleFile} {
					if ef == "" {
						continue
					}
					_, ok := slices.BinarySearchFunc(s.Members, ef, func(m member, name string) int { return strings.Compare(m.Name, name) })
					if !ok || !strings.HasSuffix(ef, ".safetensors") {
						return errors.New("configuration refers to engram weights outside this snapshot")
					}
				}
			}
		}
		var indexed [maxMembers]bool
		for _, name := range config.WeightMap {
			i, ok := slices.BinarySearchFunc(s.Members, name, func(m member, name string) int { return strings.Compare(m.Name, name) })
			if !ok || !strings.HasSuffix(name, ".safetensors") {
				return errors.New("index refers to weights outside this snapshot")
			}
			indexed[i] = true
		}
		if (s.Format == "Safetensors" || s.hasCustomShards()) && part.Name == "model.safetensors.index.json" {
			for i, m := range s.Members {
				if strings.HasSuffix(m.Name, ".safetensors") && !strings.HasPrefix(m.Name, "engram/") && !indexed[i] {
					return errors.New("index does not cover all weights in this snapshot")
				}
			}
		}
	}
	return nil
}

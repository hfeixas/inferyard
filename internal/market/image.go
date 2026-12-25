package market

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// A gateway needs neither a Docker daemon nor registry credentials. Only the
// built-in repositories can be queried. Never forward bearer tokens to a CDN.
type registry struct {
	repo, token string
	expires     time.Time
}

var registryHTTP = &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
	req.Header.Del("Authorization")
	req.Header.Del("Referer")
	host := req.URL.Host
	if len(via) > 3 || req.URL.Scheme != "https" || req.URL.User != nil ||
		(host != "production.cloudflare.docker.com" && host != "production.cloudfront.docker.com" && !strings.HasSuffix(host, ".r2.cloudflarestorage.com")) {
		return errRedirect
	}
	return nil
}}

func registryGet(ctx context.Context, address, token string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/octet-stream")
	}
	resp, err := registryHTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot reach Docker Hub or its download service")
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("Docker Hub: HTTP %d (%s)", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	return resp.Body, nil
}

func (r *registry) open(ctx context.Context, key string) (io.ReadCloser, error) {
	if time.Now().After(r.expires) {
		body, err := registryGet(ctx, "https://auth.docker.io/token?service=registry.docker.io&scope=repository:"+r.repo+":pull", "")
		if err != nil {
			return nil, err
		}
		var auth struct {
			Token string
			TTL   int `json:"expires_in"`
		}
		err = json.NewDecoder(io.LimitReader(body, 64<<10)).Decode(&auth)
		body.Close()
		if err != nil || auth.Token == "" {
			return nil, errors.New("Docker Hub did not issue a pull token")
		}
		r.token, r.expires = auth.Token, time.Now().Add(time.Duration(auth.TTL-15)*time.Second)
	}
	return registryGet(ctx, "https://registry-1.docker.io/v2/"+r.repo+"/"+key, r.token)
}

type imagePart struct {
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

func (p imagePart) path() string { return "blobs/sha256/" + strings.TrimPrefix(p.Digest, "sha256:") }

type imageManifest struct {
	MediaType string      `json:"mediaType"`
	Config    imagePart   `json:"config"`
	Layers    []imagePart `json:"layers"`
}

// Cache and tunnel framing: exact manifest bytes, config, then unique blobs
// in first-use order. The manifest pin authenticates every digest and length.
func (e Engine) parseImage(data []byte) (imageManifest, []imagePart, error) {
	var m imageManifest
	if fmt.Sprintf("%x", sha256.Sum256(data)) != e.SHA256 || json.Unmarshal(data, &m) != nil || m.Config.Digest != e.imageID {
		return m, nil, errors.New("Docker image manifest does not match this release")
	}
	parts := []imagePart{m.Config}
	seen := map[string]bool{m.Config.Digest: true}
	size := int64(len(data)) + m.Config.Size
	for _, p := range m.Layers {
		if !seen[p.Digest] {
			seen[p.Digest] = true
			parts = append(parts, p)
			size += p.Size
		}
	}
	if size != e.Size {
		return m, nil, errors.New("incorrect Docker image size")
	}
	return m, parts, nil
}

func (p imagePart) copy(dst io.Writer, src io.Reader, buf []byte) error {
	h := sha256.New()
	n, err := io.CopyBuffer(io.MultiWriter(dst, h), io.LimitReader(src, p.Size), buf)
	if err != nil {
		return err
	}
	if n != p.Size || fmt.Sprintf("sha256:%x", h.Sum(nil)) != p.Digest {
		return errors.New("incomplete or corrupt Docker image layer")
	}
	return nil
}

// DownloadImage writes a verified, compressed engine bundle in the gateway's private staging directory.
func (e Engine) DownloadImage(ctx context.Context, path string, progress io.Writer) error {
	r := registry{repo: e.Image}
	body, err := r.open(ctx, "manifests/sha256:"+e.SHA256)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(body, e.manifestSize+1))
	body.Close()
	if err != nil {
		return err
	}
	_, parts, err := e.parseImage(data)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	dst := io.MultiWriter(file, progress)
	if _, err := dst.Write(data); err != nil {
		return err
	}
	buf := make([]byte, 128<<10)
	for _, p := range parts {
		body, err := r.open(ctx, "blobs/"+p.Digest)
		if err != nil {
			return err
		}
		err = p.copy(dst, body, buf)
		if err == nil {
			err = expectEnd(body)
		}
		body.Close()
		if err != nil {
			return err
		}
	}
	return file.Sync()
}

// Reconstruct the Docker load archive on the device, never accepting tar
// metadata, tags or paths from a peer. No bytes reach Docker until verified.
func (e Engine) imageArchive(dst io.Writer, src io.Reader) error {
	data := make([]byte, e.manifestSize)
	if _, err := io.ReadFull(src, data); err != nil {
		return err
	}
	m, parts, err := e.parseImage(data)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(dst)
	header := func(name string, size int64) error {
		return tw.WriteHeader(&tar.Header{Name: name, Size: size, Mode: 0600})
	}
	buf := make([]byte, 128<<10)
	for _, p := range parts {
		if err := header(p.path(), p.Size); err != nil {
			return err
		}
		if err := p.copy(tw, src, buf); err != nil {
			return err
		}
	}
	if err := expectEnd(src); err != nil {
		return err
	}
	tag := e.imageTag()
	// Docker's classic storage driver consumes manifest.json; containerd uses index.json.
	layers := make([]string, len(m.Layers))
	for i, p := range m.Layers {
		layers[i] = p.path()
	}
	legacy, _ := json.Marshal([]any{map[string]any{"Config": m.Config.path(), "RepoTags": []string{tag}, "Layers": layers}})
	index, _ := json.Marshal(map[string]any{"schemaVersion": 2, "manifests": []any{map[string]any{
		"mediaType": m.MediaType, "size": len(data), "digest": "sha256:" + e.SHA256,
		"annotations": map[string]string{"io.containerd.image.name": "docker.io/" + tag, "org.opencontainers.image.ref.name": e.ID},
	}}})
	for name, b := range map[string][]byte{"blobs/sha256/" + e.SHA256: data, "index.json": index, "oci-layout": []byte(`{"imageLayoutVersion":"1.0.0"}`), "manifest.json": legacy} {
		if err := header(name, int64(len(b))); err != nil {
			return err
		}
		if _, err := tw.Write(b); err != nil {
			return err
		}
	}
	return tw.Close()
}

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"

	"github.com/hfeixas/inferyard/internal/market"
)

// Shelf engines initially list cold models. Only the managed child, after its
// listener is identified, may receive a load request. Never follow redirects.
func (a *Agent) loadModel(ctx context.Context, run market.Run, e market.Engine) error {
	client := http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	post := func(path string, data any) error {
		var body []byte
		if data != nil {
			body, _ = json.Marshal(data)
		}
		req, err := http.NewRequestWithContext(ctx, "POST", "http://127.0.0.1:"+strconv.Itoa(run.Port)+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("loading %s: %w", run.Name, err)
		}
		defer res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			var msg struct{ Error, Detail string }
			json.NewDecoder(io.LimitReader(res.Body, 1024)).Decode(&msg)
			return fmt.Errorf("%s refused to load %s (%s): %s%s", e.Name, run.Name, res.Status, msg.Error, msg.Detail)
		}
		return nil
	}
	if e.Name == "oMLX" {
		return post("/v1/models/"+url.PathEscape(run.Name)+"/load", nil)
	}
	// Ollama imports a GGUF by blob digest. The private store lives alongside
	// these weights, not under the user's ~/.ollama. Link rather than copy GB.
	dir := filepath.Join(a.o.MarketDir, run.Model)
	blobs := filepath.Join(dir, "ollama", "blobs")
	if err := os.MkdirAll(blobs, 0700); err != nil {
		return err
	}
	if err := os.Link(filepath.Join(dir, "model.gguf"), filepath.Join(blobs, "sha256-"+run.Model)); err != nil && !os.IsExist(err) {
		return err
	}
	if err := post("/api/create", map[string]any{"model": run.Name, "files": map[string]string{"model.gguf": "sha256:" + run.Model}, "stream": false}); err != nil {
		return err
	}
	return post("/api/generate", map[string]any{"model": run.Name, "stream": false, "keep_alive": -1})
}

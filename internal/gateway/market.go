package gateway

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hfeixas/inferyard/internal/market"
)

// One engine download at the gateway, plus decoupled transfer and service-control
// lanes per device so a long weight download never blocks stopping or restarting a server.
type marketplace struct {
	dir      string
	mu       sync.Mutex
	seq      uint64
	jobs     map[string]*transfer
	controls map[string]*transfer
	closed   bool
	wg       sync.WaitGroup
	download func(context.Context, string) (io.ReadCloser, error)
}

type transfer struct {
	ID      string `json:"id"`
	Action  string `json:"action"`
	Label   string `json:"label"`
	Total   int64  `json:"total"`
	Done    bool   `json:"done"`
	Error   string `json:"error,omitempty"`
	engine  string
	seq     uint64
	began   time.Time
	ended   time.Time
	cancel  context.CancelFunc
	written atomic.Int64
}

func (t *transfer) Write(p []byte) (int, error) {
	t.written.Add(int64(len(p)))
	return len(p), nil
}

func (m *marketplace) init(dir string) {
	m.dir = filepath.Join(dir, "engines")
	m.jobs = make(map[string]*transfer)
	m.controls = make(map[string]*transfer)
	m.download = market.Download
}

func (m *marketplace) close() {
	m.mu.Lock()
	m.closed = true
	for _, t := range m.jobs {
		t.cancel()
	}
	for _, t := range m.controls {
		t.cancel()
	}
	m.mu.Unlock()
	m.wg.Wait()
}

func (g *Gateway) marketRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/market", g.admin(g.marketView))
	mux.HandleFunc("GET /api/market/services", g.admin(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("machine")
		g.fleet.mu.RLock()
		m := g.fleet.machines[id]
		inspect := m != nil && m.Controls
		g.fleet.mu.RUnlock()
		services := []market.Service{}
		if inspect && bad(w, g.inspect(r.Context(), id, "services", &services)) {
			return
		}
		reply(w, map[string]any{"services": services, "operation": g.market.controlProgress(id)})
	}))
	mux.HandleFunc("POST /api/market", g.admin(g.marketChange))
	mux.HandleFunc("DELETE /api/market", g.admin(func(w http.ResponseWriter, r *http.Request) {
		m := &g.market
		machine, jobID := r.URL.Query().Get("machine"), r.URL.Query().Get("id")
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, lane := range []map[string]*transfer{m.jobs, m.controls} {
			if t := lane[machine]; t != nil && t.ID == jobID && !t.Done {
				t.cancel()
				w.WriteHeader(204)
				return
			}
		}
		http.Error(w, "this operation is no longer active", 409)
	}))
	mux.HandleFunc("DELETE /api/market/cache", g.admin(func(w http.ResponseWriter, r *http.Request) {
		e, found := market.FindEngine(r.URL.Query().Get("engine"))
		if !found {
			http.Error(w, "choose a published engine build", 400)
			return
		}
		m := &g.market
		m.mu.Lock()
		for _, t := range m.jobs {
			if t != nil && !t.Done && t.engine == e.ID {
				m.mu.Unlock()
				http.Error(w, "this build is currently transferring; cancel or wait for it first", 409)
				return
			}
		}
		path := filepath.Join(m.dir, e.SHA256)
		err := os.Remove(path)
		m.mu.Unlock()
		if err != nil && !os.IsNotExist(err) {
			http.Error(w, err.Error(), 500)
			return
		}
		w.WriteHeader(204)
	}))
	mux.HandleFunc("GET /api/market/hub", g.admin(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		var result any
		var err error
		search, files := market.Search, market.Files
		switch r.URL.Query().Get("format") {
		case "MLX":
			search, files = market.SearchMLX, market.FilesMLX
		case "Safetensors":
			search, files = market.SearchSafetensors, market.FilesSafetensors
		case "", "GGUF":
		default:
			http.Error(w, "choose GGUF, MLX or Safetensors weights", 400)
			return
		}
		if repo := r.URL.Query().Get("repo"); repo != "" {
			result, err = files(ctx, repo)
		} else {
			result, err = search(ctx, r.URL.Query().Get("q"))
		}
		if !bad(w, err) {
			reply(w, result)
		}
	}))
	mux.HandleFunc("GET /api/market/command", g.admin(func(w http.ResponseWriter, r *http.Request) {
		port, err := strconv.Atoi(r.URL.Query().Get("port"))
		if err != nil || port < 1 || port > 65535 {
			http.Error(w, "select a running server", 400)
			return
		}
		var out struct {
			Command string `json:"command"`
			Managed bool   `json:"managed"`
		}
		if !bad(w, g.inspect(r.Context(), r.URL.Query().Get("machine"), "command?port="+strconv.Itoa(port), &out)) {
			reply(w, out)
		}
	}))
}

func (g *Gateway) deviceTransport(id string) (*http.Transport, error) {
	g.fleet.mu.RLock()
	defer g.fleet.mu.RUnlock()
	m := g.fleet.machines[id]
	if m == nil || m.away() || m.door != nil || m.transport == nil {
		return nil, errors.New("choose a connected machine running the Inferyard agent")
	}
	return m.transport, nil
}

func (g *Gateway) inspect(ctx context.Context, machine, endpoint string, out any) error {
	tr, err := g.deviceTransport(machine)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://agent/yard/"+endpoint, nil)
	return atDevice(tr, req, out)
}

func atDevice(tr *http.Transport, req *http.Request, out any) error {
	res, err := tr.RoundTrip(req)
	if err != nil {
		return fmt.Errorf("lost contact with the agent: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == 404 {
		return errors.New("update the agent and use a verified connection without --plain")
	}
	if res.StatusCode >= 300 {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return fmt.Errorf("agent: %s", strings.TrimSpace(string(text)))
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
	}
	return nil
}

func (g *Gateway) marketView(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("machine")
	m := &g.market
	out := map[string]any{"engines": market.Engines}
	if id != "" {
		var device market.Device
		if err := g.inspect(r.Context(), id, "device", &device); err != nil {
			out["problem"] = err.Error()
		} else {
			out["device"] = device
		}
	}
	cached := []string{}
	var cacheBytes int64
	seenDigest := map[string]bool{}
	for _, e := range market.Engines {
		if info, err := os.Stat(filepath.Join(m.dir, e.SHA256)); err == nil && info.Size() == e.Size {
			cached = append(cached, e.ID)
			if !seenDigest[e.SHA256] {
				seenDigest[e.SHA256] = true
				cacheBytes += e.Size
			}
		}
	}
	out["cached"] = cached
	out["cacheBytes"] = cacheBytes
	out["download"] = m.jobProgress("")
	if id != "" {
		out["operation"] = m.deviceProgress(id)
		out["transfer"] = m.jobProgress(id)
		out["control"] = m.controlProgress(id)
	}
	reply(w, out)
}

func progressSnapshot(t *transfer) map[string]any {
	if t == nil {
		return nil
	}
	bytes := t.written.Load()
	end := time.Now()
	if t.Done && !t.ended.IsZero() {
		end = t.ended
	}
	elapsed := max(time.Duration(0), end.Sub(t.began))
	var bps int64
	if !t.Done && bytes > 0 && elapsed >= 250*time.Millisecond {
		bps = int64(float64(bytes) / elapsed.Seconds())
	}
	return map[string]any{
		"id":        t.ID,
		"action":    t.Action,
		"label":     t.Label,
		"total":     t.Total,
		"bytes":     bytes,
		"bps":       bps,
		"elapsedMs": elapsed.Milliseconds(),
		"done":      t.Done,
		"error":     t.Error,
	}
}

func (m *marketplace) jobProgress(id string) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return progressSnapshot(m.jobs[id])
}

func (m *marketplace) controlProgress(id string) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return progressSnapshot(m.controls[id])
}

func (m *marketplace) deviceProgress(id string) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, c := m.jobs[id], m.controls[id]
	switch {
	case j == nil:
		return progressSnapshot(c)
	case c == nil:
		return progressSnapshot(j)
	case !c.Done && j.Done:
		return progressSnapshot(c)
	case !j.Done && c.Done:
		return progressSnapshot(j)
	case c.seq > j.seq:
		return progressSnapshot(c)
	default:
		return progressSnapshot(j)
	}
}

func (g *Gateway) marketChange(w http.ResponseWriter, r *http.Request) {
	var in market.Change
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		http.Error(w, "invalid marketplace action", 400)
		return
	}
	id := r.URL.Query().Get("machine")
	t := &transfer{ID: rand.Text(), Action: in.Action, began: time.Now()}
	e, found := market.FindEngine(in.Engine)
	isTransfer := false
	switch in.Action {
	case "download", "push":
		if !found {
			http.Error(w, "choose a published engine build", 400)
			return
		}
		isTransfer = true
		t.engine = e.ID
		t.Label, t.Total = e.Name+" · "+e.Optimization+" · "+e.OS+"/"+e.Arch, e.Size
	case "model":
		if in.File == nil || !in.File.Valid() {
			http.Error(w, "choose GGUF, MLX or Safetensors weights from Hugging Face", 400)
			return
		}
		isTransfer = true
		t.Label, t.Total = in.File.Name, in.File.Size
	case "remove-engine":
		if !found {
			http.Error(w, "choose a published engine build", 400)
			return
		}
		t.engine = e.ID
		t.Label = "Remove " + e.Name
	case "start", "restart", "recovery":
		if in.Service == "" || in.Run == "" {
			http.Error(w, "select a registered service and its current state", 400)
			return
		}
		t.Label = map[string]string{"start": "Start server", "restart": "Restart server", "recovery": "Update recovery"}[in.Action]
	case "serve", "stop", "remove":
		t.Label = map[string]string{"serve": "Serve model", "stop": "Stop engine", "remove": "Remove model"}[in.Action]
	default:
		http.Error(w, "unknown marketplace action", 400)
		return
	}
	var tr *http.Transport
	if in.Action == "download" {
		id = ""
	} else {
		var err error
		tr, err = g.deviceTransport(id)
		if bad(w, err) {
			return
		}
	}
	m := &g.market
	m.mu.Lock()
	lane := m.controls
	if isTransfer {
		lane = m.jobs
	}
	if last := lane[id]; m.closed || last != nil && !last.Done {
		m.mu.Unlock()
		http.Error(w, "another change is in progress; wait for it to finish", 409)
		return
	}
	m.seq++
	t.seq = m.seq
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Hour)
	t.cancel = cancel
	lane[id] = t
	m.wg.Go(func() {
		defer cancel()
		err := m.apply(ctx, tr, t, in, e)
		m.mu.Lock()
		defer m.mu.Unlock()
		t.Done, t.ended = true, time.Now()
		if err != nil {
			t.Error = err.Error()
			if ctx.Err() == context.Canceled {
				t.Error = "Cancelled. Check the machine before retrying."
			}
		}
	})
	m.mu.Unlock()
	reply(w, map[string]string{"id": t.ID})
}

func (m *marketplace) apply(ctx context.Context, tr *http.Transport, t *transfer, in market.Change, e market.Engine) error {
	if in.Action == "download" {
		if err := os.MkdirAll(m.dir, 0700); err != nil {
			return err
		}
		tmp, err := os.MkdirTemp(m.dir, ".download-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		path := filepath.Join(tmp, "archive")
		if e.Image != "" {
			if err := e.DownloadImage(ctx, path, t); err != nil {
				return err
			}
		} else {
			body, err := m.download(ctx, e.URL)
			if err != nil {
				return err
			}
			defer body.Close()
			if err := market.Receive(path, io.TeeReader(body, t), e.Size, e.SHA256); err != nil {
				return err
			}
		}
		return os.Rename(path, filepath.Join(m.dir, e.SHA256))
	}
	var body io.Reader
	switch in.Action {
	case "push":
		file, err := os.Open(filepath.Join(m.dir, e.SHA256))
		if err != nil {
			return errors.New("download this engine to the gateway first")
		}
		defer file.Close()
		body = io.TeeReader(io.LimitReader(file, t.Total+1), t)
	case "model":
		if in.File.Format != "" {
			stream, err := market.StreamSnapshot(ctx, *in.File, t)
			if err != nil {
				return err
			}
			defer stream.Close()
			body = stream
		} else {
			src, err := m.download(ctx, in.File.URL())
			if err != nil {
				return err
			}
			defer src.Close()
			body = io.TeeReader(io.LimitReader(src, t.Total+1), t)
		}
	}
	meta, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, "POST", "http://agent/yard/change", body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Yard-Change", string(meta))
	return atDevice(tr, req, nil)
}

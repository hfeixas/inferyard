package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/market"
)

func TestMarketAdminAndAgentConsent(t *testing.T) {
	y := newYard(t)
	for _, endpoint := range []string{"GET /api/market", "GET /api/market/services?machine=box", "GET /api/market/command?machine=box&port=8080", "GET /api/market/hub", "POST /api/market", "DELETE /api/market", "DELETE /api/market/cache?engine=x"} {
		method, path, _ := strings.Cut(endpoint, " ")
		if r, _ := y.send(method, path, "{}"); r.StatusCode != 401 {
			t.Fatalf("client allowed to %s: %s", endpoint, r.Status)
		}
	}
	y.engine("box", []string{"model"}, 1, nil)
	if res, _ := y.send("GET", "/api/market/hub?format=pickle", "", y.admin()...); res.StatusCode != 400 {
		t.Fatal("accepted an unsupported weight format")
	}
	if res, body := y.send("GET", "/api/market?machine=box", "", y.admin()...); res.StatusCode != 200 || !strings.Contains(body, `"enabled":false`) {
		t.Fatalf("discovery-only agent: %s %s", res.Status, body)
	}
	s := y.g.fleet.view()[0].Servers[0]
	res, body := y.send("GET", fmt.Sprintf("/api/market/command?machine=box&port=%d", s.Port), "", y.admin()...)
	if res.StatusCode != 200 || !strings.Contains(body, `"command":""`) || strings.Contains(body, "secret-of-box") {
		t.Fatalf("unavailable command: %s %s", res.Status, body)
	}
	if res, _ := y.send("GET", "/api/market/command?machine=box&port=22", "", y.admin()...); res.StatusCode != 400 {
		t.Fatal("inspected a port not in the fleet")
	}
	for _, body := range []string{`{"action":"download","engine":"../../local"}`, `{"action":"serve","argv":["bad"]}`, `{"action":"model","file":{"repo":"../local"}}`} {
		if res, _ := y.post("/api/market?machine=box", body, y.admin()...); res.StatusCode != 400 {
			t.Fatalf("accepted %s", body)
		}
	}
	for _, action := range []string{"start", "restart", "recovery"} {
		if res, _ := y.post("/api/market?machine=box", `{"action":"`+action+`","service":"yard"}`, y.admin()...); res.StatusCode != 400 {
			t.Errorf("accepted %s without a service revision", action)
		}
		change := market.Change{Action: action, Service: "unit", Run: "unknown"}
		if got := marketAction(t, y, "box", change); !strings.Contains(got, "--manage") {
			t.Errorf("discovery-only agent accepted %s: %q", action, got)
		}
	}
	if got := marketAction(t, y, "box", market.Change{Action: "stop"}); !strings.Contains(got, "--manage") {
		t.Fatalf("discovery-only agent accepted change: %q", got)
	}
}

func marketAction(t *testing.T, y *yard, machine string, change market.Change) string {
	t.Helper()
	path := "/api/market?machine=" + machine
	data, _ := json.Marshal(change)
	res, text := y.post(path, string(data), y.admin()...)
	if res.StatusCode != 200 {
		t.Fatal(res.Status, text)
	}
	var result string
	within(t, 4*time.Second, change.Action, func() bool {
		_, text := y.send("GET", path, "", y.admin()...)
		var v struct{ Operation, Download transfer }
		if err := json.Unmarshal([]byte(text), &v); err != nil {
			t.Fatal(err)
		}
		job := &v.Operation
		if machine == "" {
			job = &v.Download
		}
		result = job.Error
		return job.Done
	})
	return result
}

func TestMarketTransferIntegrity(t *testing.T) {
	y := newYard(t)
	root := t.TempDir()
	u, _ := url.Parse(y.url)
	a := agent.New(agent.Options{Gateway: u, Token: y.own.Join, ID: "box", Name: "box", MarketDir: root, Log: slog.New(slog.DiscardHandler),
		Find: func(context.Context, detect.Options) ([]detect.Server, error) { return nil, nil }})
	go a.Run(t.Context())
	within(t, 3*time.Second, "agent connected", func() bool { return y.online("box") })
	const weights = "GGUF-test-weights"
	f := market.File{Repo: "org/repo", Name: "Q4_K_M/model.gguf", Size: int64(len(weights)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(weights))), Revision: strings.Repeat("1", 40)}
	y.g.market.download = func(_ context.Context, address string) (io.ReadCloser, error) {
		if address != f.URL() && address != market.Engines[0].URL {
			return nil, fmt.Errorf("unexpected URL: %s", address)
		}
		return io.NopCloser(strings.NewReader(weights)), nil
	}
	if err := marketAction(t, y, "", market.Change{Action: "download", Engine: market.Engines[0].ID}); !strings.Contains(err, "bytes") {
		t.Fatalf("truncated build: %q", err)
	}
	if entries, err := os.ReadDir(y.g.market.dir); err != nil || len(entries) != 0 {
		t.Fatalf("bad download visible: %v %v", entries, err)
	}
	wrong := f
	wrong.SHA256 = strings.Repeat("0", 64)
	if err := marketAction(t, y, "box", market.Change{Action: "model", File: &wrong}); !strings.Contains(err, "SHA-256") {
		t.Fatalf("bad model digest: %q", err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("failed model left files: %v", entries)
	}
	if err := marketAction(t, y, "box", market.Change{Action: "model", File: &f}); err != "" {
		t.Fatal(err)
	}
	path := filepath.Join(root, f.SHA256, "model.gguf")
	if data, err := os.ReadFile(path); err != nil || string(data) != weights {
		t.Fatalf("device received %q, %v", data, err)
	}
	_, body := y.send("GET", "/api/fleet", "")
	if strings.Contains(body, f.SHA256) || strings.Contains(body, f.Name) {
		t.Fatal("client saw private model inventory")
	}
	if err := marketAction(t, y, "box", market.Change{Action: "remove", Model: f.SHA256}); err != "" {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("model not removed: %v", err)
	}
}

func TestMarketCacheCleanupAndDecoupledControl(t *testing.T) {
	y := newYard(t)
	root := t.TempDir()
	u, _ := url.Parse(y.url)
	a := agent.New(agent.Options{Gateway: u, Token: y.own.Join, ID: "box", Name: "box", MarketDir: root, Log: slog.New(slog.DiscardHandler),
		Find: func(context.Context, detect.Options) ([]detect.Server, error) { return nil, nil }})
	go a.Run(t.Context())
	within(t, 3*time.Second, "agent connected", func() bool { return y.online("box") })

	// Seed a cached archive matching Engines[0] size and test cacheBytes + DELETE /api/market/cache.
	e := market.Engines[0]
	if err := os.MkdirAll(y.g.market.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cachedPath := filepath.Join(y.g.market.dir, e.SHA256)
	cf, err := os.Create(cachedPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := cf.Truncate(e.Size); err != nil {
		cf.Close()
		t.Fatal(err)
	}
	cf.Close()

	res, body := y.send("GET", "/api/market?machine=box", "", y.admin()...)
	if res.StatusCode != 200 || !strings.Contains(body, fmt.Sprintf(`"cacheBytes":%d`, e.Size)) {
		t.Fatalf("expected cacheBytes %d: %s", e.Size, body)
	}
	if res, _ := y.send("DELETE", "/api/market/cache?engine=unknown-build", "", y.admin()...); res.StatusCode != 400 {
		t.Fatalf("accepted unknown engine cache delete: %d", res.StatusCode)
	}
	if res, _ := y.send("DELETE", "/api/market/cache?engine="+url.QueryEscape(e.ID), "", y.admin()...); res.StatusCode != 204 {
		t.Fatalf("failed to delete cached engine: %d", res.StatusCode)
	}
	if _, err := os.Stat(cachedPath); !os.IsNotExist(err) {
		t.Fatalf("cached archive still on disk: %v", err)
	}

	// Start a slow streaming model transfer and verify service control lane is NOT blocked.
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	const weights = "GGUF-slow-stream-weights"
	f := market.File{Repo: "org/repo", Name: "slow.gguf", Size: int64(len(weights)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(weights))), Revision: strings.Repeat("2", 40)}
	y.g.market.download = func(ctx context.Context, _ string) (io.ReadCloser, error) {
		pr, pw := io.Pipe()
		go func() {
			defer pw.Close()
			_, _ = pw.Write([]byte(weights[:4]))
			close(started)
			select {
			case <-release:
				_, _ = pw.Write([]byte(weights[4:]))
			case <-ctx.Done():
			}
		}()
		return pr, nil
	}
	data, _ := json.Marshal(market.Change{Action: "model", File: &f})
	res, text := y.post("/api/market?machine=box", string(data), y.admin()...)
	if res.StatusCode != 200 {
		t.Fatalf("model download start: %s %s", res.Status, text)
	}
	var job struct{ ID string }
	_ = json.Unmarshal([]byte(text), &job)
	<-started

	// Services endpoint must not report a blocking control operation while transfer streams.
	_, svcBody := y.send("GET", "/api/market/services?machine=box", "", y.admin()...)
	if !strings.Contains(svcBody, `"operation":null`) {
		t.Fatalf("transfer leaked into service control operation: %s", svcBody)
	}
	// Control lane action runs independently without 409 conflict against the active download.
	stopRes, stopBody := y.post("/api/market?machine=box", `{"action":"stop","run":"none"}`, y.admin()...)
	if stopRes.StatusCode != 200 {
		t.Fatalf("control lane blocked by active transfer: %s %s", stopRes.Status, stopBody)
	}
	// Cancel the streaming transfer cleanly.
	delRes, _ := y.send("DELETE", "/api/market?machine=box&id="+url.QueryEscape(job.ID), "", y.admin()...)
	if delRes.StatusCode != 204 {
		t.Fatalf("cancel active transfer: %d", delRes.StatusCode)
	}
}

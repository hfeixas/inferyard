package agent

import (
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hfeixas/inferyard/internal/market"
)

func TestMarketMacModelCompatibility(t *testing.T) {
	gguf := market.File{Name: "weights.gguf", SHA256: strings.Repeat("a", 64)}
	mlx := market.File{Name: "Qwen3.5-2B-4bit", Format: "MLX", SHA256: strings.Repeat("b", 64)}
	draft := market.File{Name: "Qwen-DFlash2", Format: "DFlash2", SHA256: strings.Repeat("c", 64)}
	for _, e := range market.Engines {
		if e.OS != "darwin" {
			continue
		}
		wantGGUF := e.Name != "TensorFold" && e.Name != "oMLX" && e.Name != "vLLM" && e.Name != "SGLang"
		wantMLX := !wantGGUF || e.Name == "Splash" || e.Name == "mlx-serve"
		if e.Supports(gguf) != wantGGUF || e.Supports(mlx) != wantMLX || e.Supports(draft) {
			t.Errorf("%s accepts incompatible weights", e.ID)
		}
	}
	if got := weightPath("/models", mlx); got != "/models/Qwen3.5-2B-4bit-bbbbbbbb" {
		t.Errorf("model would be served as %q", got)
	}
}

func TestMarketOnlyManagesItsChild(t *testing.T) {
	root := t.TempDir()
	a := &Agent{o: Options{MarketDir: root, Plain: true}}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest("GET", "/yard/device", nil))
	if w.Code != 404 {
		t.Fatal("unverified gateway could inspect managed files")
	}
	a.o.Plain = false
	var e market.Engine
	for _, build := range market.Engines {
		if compatible(build) {
			e = build
			break
		}
	}
	if e.ID == "" {
		t.Skip("no published build on this platform")
	}
	const weights = "GGUF-weights"
	f := market.File{Repo: "org/repo", Name: "model.gguf", Size: int64(len(weights)), Revision: strings.Repeat("1", 40), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(weights)))}
	if err := a.install(httptest.NewRequest("POST", "/yard/change", strings.NewReader(weights)), market.Change{Action: "model", File: &f}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, e.ID), 0700); err != nil {
		t.Fatal(err)
	}
	// An empty installation can't launch. A failed replacement must restore
	// the exact process the agent started, not a command from the request.
	if err := a.launch(market.Run{Engine: e.ID, Model: f.SHA256}, []string{"/bin/sleep", "60"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.yard.shutdown)
	before, _ := a.inventory()
	for _, build := range market.Engines {
		if !compatible(build) || (build.Name != "Splash" && build.Name != "oMLX") {
			continue
		}
		if err := os.Mkdir(filepath.Join(root, build.ID), 0700); err != nil {
			t.Fatal(err)
		}
		// No draft for Splash; a GGUF instead of a model directory for oMLX.
		err := a.switchModel(t.Context(), market.Change{Action: "serve", Engine: build.ID, Run: before.Run.ID, Model: f.SHA256, Context: 4096})
		if now, _ := a.inventory(); err == nil || now.Run == nil || now.Run.ID != before.Run.ID {
			t.Fatalf("invalid %s switch interrupted the current model: %v", build.Name, err)
		}
	}
	for _, change := range []market.Change{
		{Action: "serve", Run: before.Run.ID, Context: 4096, Engine: e.ID, Model: f.SHA256, Draft: f.SHA256},
		{Action: "stop", Run: "stale"},
		{Action: "serve", Context: 4096, Engine: e.ID, Model: f.SHA256},
		{Action: "serve", Run: before.Run.ID, Context: 4096, Engine: "../../bad", Model: f.SHA256},
		{Action: "serve", Run: before.Run.ID, Context: 4096, Engine: e.ID, Model: "missing"},
		{Action: "serve", Run: before.Run.ID, Context: -1, Engine: e.ID, Model: f.SHA256},
		{Action: "serve", Run: before.Run.ID, Context: 4096, Engine: e.ID, Model: f.SHA256, Tuning: market.Tuning{Parallel: 2}},
		{Action: "remove", Model: f.SHA256},
		{Action: "remove-engine", Engine: e.ID},
	} {
		if err := a.apply(httptest.NewRequest("POST", "/yard/change", nil), change); err == nil {
			t.Fatalf("accepted %+v", change)
		}
		if now, _ := a.inventory(); now.Run == nil || now.Run.ID != before.Run.ID {
			t.Fatalf("invalid change stopped the working process: %+v", change)
		}
	}
	err := a.switchModel(t.Context(), market.Change{Action: "serve", Run: before.Run.ID, Context: 4096, Engine: e.ID, Model: f.SHA256})
	after, _ := a.inventory()
	if err == nil || after.Run == nil || after.Run.ID == before.Run.ID || after.Run.Command != before.Run.Command {
		t.Fatalf("did not restore previous launch: %+v, %v", after.Run, err)
	}
	if err := a.switchModel(t.Context(), market.Change{Action: "stop", Run: after.Run.ID}); err != nil {
		t.Fatal(err)
	}
	if now, _ := a.inventory(); now.Run != nil || len(now.Models) != 1 {
		t.Fatal("stop should leave installed weights but no process")
	}
	if err := a.saveLaunch(market.Run{Engine: e.ID, Model: f.SHA256, Name: "saved", Port: 8123, Context: 4096}); err != nil {
		t.Fatal(err)
	}
	if err := a.apply(httptest.NewRequest("POST", "/yard/change", nil), market.Change{Action: "remove-engine", Engine: e.ID}); err != nil {
		t.Fatalf("remove-engine failed after stop: %v", err)
	}
	if now, _ := a.inventory(); slices.Contains(now.Engines, e.ID) || now.Saved != nil {
		t.Fatalf("remove-engine left engine or stale saved launch: %+v", now)
	}
}

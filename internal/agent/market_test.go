package agent

import (
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hfeixas/inferyard/internal/market"
)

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
	if err := a.install(strings.NewReader(weights), market.Change{Action: "model", File: &f}); err != nil {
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
	for _, change := range []market.Change{
		{Action: "stop", Run: "stale"},
		{Action: "serve", Context: 4096, Engine: e.ID, Model: f.SHA256},
		{Action: "serve", Run: before.Run.ID, Context: 4096, Engine: "../../bad", Model: f.SHA256},
		{Action: "serve", Run: before.Run.ID, Context: 4096, Engine: e.ID, Model: "missing"},
		{Action: "serve", Run: before.Run.ID, Context: -1, Engine: e.ID, Model: f.SHA256},
		{Action: "remove", Model: f.SHA256},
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
}

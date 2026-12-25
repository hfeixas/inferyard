package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/market"
)

func TestRegisteredServicesDoNotEnableMarket(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "services.json")
	if err := os.WriteFile(file, []byte(`[{"unit":"test-only.service","port":18181,"name":"Test","memoryGiB":4}]`), 0600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{o: Options{Plain: true}}
	if err := a.o.RegisterServices(file, root); err == nil {
		t.Fatal("unverified connection allowed service control")
	}
	a.o.Plain = false
	if err := a.o.RegisterServices(file, root); err != nil {
		t.Fatal(err)
	}
	if err := a.initServices(); err != nil {
		t.Fatal(err)
	}
	s := a.services()[0]
	for _, change := range []market.Change{
		{Action: "model"}, {Action: "push", Service: s.ID, Run: s.Run}, {Action: "serve", Service: s.ID, Run: s.Run},
		{Action: "start", Service: "test-only.service", Run: s.Run}, {Action: "restart", Service: s.ID, Run: "stale"},
		{Action: "recovery", Service: "../unknown", Run: s.Run, AutoRestart: true},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/yard/change", nil)
		data, _ := json.Marshal(change)
		r.Header.Set("X-Yard-Change", string(data))
		a.ServeHTTP(w, r)
		if w.Code < 400 {
			t.Fatalf("allowed unregistered action %+v", change)
		}
	}
	if err := a.controlService(t.Context(), market.Change{Action: "recovery", Service: s.ID, Run: s.Run, AutoRestart: true}, false); err != nil {
		t.Fatal(err)
	}
	next := &Agent{o: a.o}
	if err := next.initServices(); err != nil {
		t.Fatal(err)
	}
	if next.services()[0].Run == s.Run || !next.services()[0].AutoRestart {
		t.Fatal("lost recovery setting or reused stale revision")
	}
}

func TestSavedDeploymentDoesNotExecuteRecordedCommand(t *testing.T) {
	root := t.TempDir()
	a := &Agent{o: Options{MarketDir: root}}
	run := market.Run{ID: "stale", Engine: "missing", Model: "old", Draft: "draft", Name: "Example", Command: "unsafe command", Port: 8400, Context: 32768, Tuning: market.Tuning{Parallel: 2, Memory: 60, KVCache: "fp8", Quantization: "awq"}}
	if err := a.saveLaunch(run); err != nil {
		t.Fatal(err)
	}
	next := &Agent{o: a.o}
	if err := next.initServices(); err != nil {
		t.Fatal(err)
	}
	d, err := next.inventory()
	run.ID, run.Command = "", ""
	if err != nil || d.Run != nil || d.Saved == nil || *d.Saved != run {
		t.Fatalf("lost launch settings: %+v (%v)", d, err)
	}
	s := next.services()[0]
	if s.Active || s.State != "stopped" {
		t.Fatal("saved settings treated as a live process")
	}
	err = next.controlService(t.Context(), market.Change{Action: "start", Service: "yard", Run: s.Run}, false)
	if err == nil || !strings.Contains(err.Error(), "push a compatible engine") {
		t.Fatalf("failed to revalidate saved engine: %v", err)
	}
}

func TestManagedServiceRestartAndCrash(t *testing.T) {
	var engine market.Engine
	for _, e := range market.Engines {
		if compatible(e) && e.Name == "llama.cpp" && (e.Optimization == "CPU" || e.Optimization == "Metal") {
			engine = e
			break
		}
	}
	if engine.ID == "" {
		t.Skip("no local llama.cpp build")
	}
	root := t.TempDir()
	a := &Agent{o: Options{MarketDir: root}}
	t.Cleanup(a.yard.shutdown)
	const data = "GGUF-test"
	f := market.File{Repo: "org/repo", Name: "test.gguf", Size: int64(len(data)), Revision: strings.Repeat("a", 40), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}
	if err := a.install(httptest.NewRequest("POST", "/yard/change", strings.NewReader(data)), market.Change{Action: "model", File: &f}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, engine.ID)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "llama-server"), []byte("#!/bin/sh\necho 'loading weights'\nexec /bin/sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	// Feed the agent's discovery result only for the currently owned process.
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	go func() {
		defer close(done)
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				a.yard.mu.Lock()
				c := a.yard.child
				if c != nil {
					a.mu.Lock()
					a.servers = []detect.Server{{Port: c.Port, State: detect.Ready, Models: []detect.Model{{ID: c.Name, Loaded: true}}}}
					a.mu.Unlock()
				}
				a.yard.mu.Unlock()
			}
		}
	}()
	if err := a.switchModel(ctx, market.Change{Action: "serve", Engine: engine.ID, Model: f.SHA256, Context: 4096}); err != nil {
		t.Fatal(err)
	}
	first := a.services()[0]
	change := func(action string) {
		t.Helper()
		if err := a.controlService(ctx, market.Change{Action: action, Service: "yard", Run: a.services()[0].Run, AutoRestart: true}, false); err != nil {
			t.Fatal(err)
		}
	}
	change("restart")
	second := a.services()[0]
	if !second.Active || second.Run == first.Run || first.Port != second.Port || !strings.Contains(second.Log, "loading weights") {
		t.Fatalf("bad restart: %+v", second)
	}
	if err := a.controlService(ctx, market.Change{Action: "stop", Service: "yard", Run: first.Run}, false); err == nil {
		t.Fatal("stale stop interrupted the new service")
	}
	change("recovery")
	change("stop")
	if s := a.services()[0]; s.Active || !s.AutoRestart || !a.yard.managed.retryAt.IsZero() {
		t.Fatalf("explicit stop scheduled a restart: %+v", s)
	}
	change("start")
	a.yard.mu.Lock()
	c := a.yard.child
	a.yard.mu.Unlock()
	if err := c.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-c.done
	if s := a.services()[0]; s.State != "failed" || s.Failure == "" || a.yard.managed.retryAt.IsZero() {
		t.Fatalf("lost failed deployment: %+v", s)
	}
	a.yard.managed.retryAt = time.Now().Add(-time.Second)
	a.recoverService(ctx, &a.yard.managed)
	if s := a.services()[0]; !s.Active || s.Port != first.Port {
		t.Fatalf("did not recover: %+v", s)
	}
	a.yard.mu.Lock()
	c = a.yard.child
	a.yard.mu.Unlock()
	if err := c.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-c.done
	if !a.yard.managed.retryAt.IsZero() {
		t.Fatal("rapid second crash would start a loop")
	}
	if err := a.apply(httptest.NewRequest("POST", "/yard/change", nil), market.Change{Action: "remove", Model: f.SHA256}); err != nil {
		t.Fatal(err)
	}
	if len(a.services()) != 0 {
		t.Fatal("removed model still has a start button")
	}
}

func TestStartupLogBoundsAndSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "startup.log")
	if err := os.WriteFile(path, []byte("old prompt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	from := logSize(path)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(f, "Authorization: Bearer private\nloading")
	f.Close()
	l := new(startupLog)
	l.readNew(path, &from)
	if text := l.text(); strings.Contains(text, "old") || strings.Contains(text, "private\n") || !strings.Contains(text, "loading") {
		t.Fatalf("unexpected log %q", text)
	}
	l.event(strings.Repeat("x", startupLimit+10))
	l.event("ready")
	l.finish()
	l.event("user data")
	if text := l.text(); len(text) > startupLimit || !strings.HasSuffix(text, "ready") {
		t.Fatal("startup output leaked post-start content or grew past its limit")
	}
}

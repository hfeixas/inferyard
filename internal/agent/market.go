package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"

	"github.com/hfeixas/inferyard/internal/market"
)

// Only the authenticated tunnel can reach these endpoints. Inventory and command
// inspection are never part of the report readable with a client's key.
type device struct {
	change   sync.Mutex // serialize service and launch mutations, not inspection or inference
	transfer sync.Mutex // serialize streaming installs so long downloads do not block service stops
	mu       sync.Mutex
	child    *child
	closed   bool
	saved    *market.Run
	managed  control
	external []*control
}

func (a *Agent) market(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == "GET" && r.URL.Path == "/yard/command":
		port, _ := strconv.Atoi(r.URL.Query().Get("port"))
		a.mu.Lock()
		for _, s := range a.servers {
			if s.Port != port {
				continue
			}
			a.mu.Unlock()
			command := s.RunCommand()
			a.yard.mu.Lock()
			managed := a.yard.child != nil && a.yard.child.Port == port
			if managed {
				command = a.yard.child.Command
			}
			a.yard.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"command": command, "managed": managed})
			return
		}
		a.mu.Unlock()
		http.Error(w, "that server is no longer running", 409)
	case r.Method == "GET" && r.URL.Path == "/yard/services":
		json.NewEncoder(w).Encode(a.services())
	case r.Method == "GET" && r.URL.Path == "/yard/device":
		status, err := a.inventory()
		status.Services = a.services()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		json.NewEncoder(w).Encode(status)
	case r.Method == "POST" && r.URL.Path == "/yard/change":
		var in market.Change
		if err := json.Unmarshal([]byte(r.Header.Get("X-Yard-Change")), &in); err != nil {
			http.Error(w, "invalid device action", 400)
			return
		}
		if a.o.MarketDir == "" && (in.Service == "" || in.Service == "yard" || len(a.o.services) == 0) {
			http.Error(w, "restart this agent with --manage to allow installations and serving", 403)
			return
		}
		lock := &a.yard.change
		if in.Service == "" && (in.Action == "push" || in.Action == "model") {
			lock = &a.yard.transfer
		}
		if !lock.TryLock() {
			http.Error(w, "another change is already in progress on this machine", 409)
			return
		}
		defer lock.Unlock()
		if err := a.apply(r, in); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func compatible(e market.Engine) bool { return e.OS == runtime.GOOS && e.Arch == runtime.GOARCH }

func (a *Agent) inventory() (market.Device, error) {
	dir := a.o.MarketDir
	out := market.Device{Enabled: dir != "", Engines: []string{}, Models: []market.File{}}
	if !out.Enabled {
		return out, nil
	}
	a.yard.mu.Lock()
	if c := a.yard.child; c != nil {
		run := c.Run
		out.Run = &run
	}
	out.Saved = a.yard.saved
	out.Failure = a.yard.managed.Failure
	a.yard.mu.Unlock()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return out, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		if e, ok := market.FindEngine(id); ok && compatible(e) {
			out.Engines = append(out.Engines, id)
		} else if len(id) == 64 {
			data, err := os.ReadFile(filepath.Join(dir, id, "source.json"))
			var f market.File
			if err == nil && json.Unmarshal(data, &f) == nil && f.Valid() && f.SHA256 == id {
				out.Models = append(out.Models, f)
			}
		}
	}
	return out, nil
}

func (a *Agent) apply(r *http.Request, in market.Change) error {
	if in.Service != "" {
		return a.controlService(r.Context(), in, false)
	}
	switch in.Action {
	case "serve", "stop":
		return a.switchModel(r.Context(), in)
	case "push", "model":
		return a.install(r, in)
	case "remove":
		stock, err := a.inventory()
		if err != nil {
			return err
		}
		for _, f := range stock.Models {
			if f.SHA256 == in.Model {
				if stock.Run != nil && (stock.Run.Model == in.Model || stock.Run.Draft == in.Model) {
					return errors.New("stop this model before removing its weights")
				}
				if stock.Saved != nil && (stock.Saved.Model == f.SHA256 || stock.Saved.Draft == f.SHA256) {
					if err := a.forgetLaunch(); err != nil {
						return err
					}
				}
				return os.RemoveAll(filepath.Join(a.o.MarketDir, f.SHA256))
			}
		}
		return errors.New("that model isn't installed here")
	case "remove-engine":
		stock, err := a.inventory()
		if err != nil {
			return err
		}
		for _, id := range stock.Engines {
			if id == in.Engine {
				if stock.Run != nil && stock.Run.Engine == id {
					return errors.New("stop this engine before removing it")
				}
				if stock.Saved != nil && stock.Saved.Engine == id {
					if err := a.forgetLaunch(); err != nil {
						return err
					}
				}
				return os.RemoveAll(filepath.Join(a.o.MarketDir, id))
			}
		}
		return errors.New("that engine isn't installed here")
	default:
		return errors.New("unknown device action")
	}
}

func (a *Agent) install(r *http.Request, in market.Change) error {
	body := r.Body
	dir := a.o.MarketDir
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".receiving-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	build := filepath.Join(tmp, "build")
	if err := os.Mkdir(build, 0700); err != nil {
		return err
	}
	var id string
	if in.Action == "push" {
		e, ok := market.FindEngine(in.Engine)
		if !ok || !compatible(e) {
			return fmt.Errorf("choose a published build for %s/%s and check the agent version", runtime.GOOS, runtime.GOARCH)
		}
		id = e.ID
		pack := filepath.Join(tmp, "archive")
		if err := e.ReceiveBuild(r.Context(), body, pack, build); err != nil {
			return fmt.Errorf("installing %s: %w", e.Name, err)
		}
		// Re-pushing a pruned Docker image restores it without replacing the
		// engine's working directory or disturbing an active container.
		if e.Image != "" {
			return os.MkdirAll(filepath.Join(dir, id), 0700)
		}
	} else {
		f := in.File
		if f == nil || !f.Valid() {
			return errors.New("choose verified GGUF, MLX or Safetensors weights")
		}
		id = f.SHA256
		path := weightPath(build, *f)
		if f.Format != "" {
			if err := os.Mkdir(path, 0700); err != nil {
				return err
			}
			if err := market.ReceiveSnapshot(path, body, *f); err != nil {
				return err
			}
		} else {
			if err := market.Receive(path, body, f.Size, id); err != nil {
				return err
			}
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			var magic [4]byte
			_, err = io.ReadFull(file, magic[:])
			file.Close()
			if err != nil || string(magic[:]) != "GGUF" {
				return errors.New("the file does not contain GGUF weights")
			}
		}
		data, _ := json.Marshal(f)
		if err := os.WriteFile(filepath.Join(build, "source.json"), data, 0600); err != nil {
			return err
		}
	}
	if err := os.Rename(build, filepath.Join(dir, id)); err != nil {
		return fmt.Errorf("could not install %s; check free space and whether it's already installed: %w", id, err)
	}
	return nil
}

package agent

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/market"
)

// A device owns at most one process group. Never signal a PID from a report,
// a request, a previous agent, or the discovery scanner.
type child struct {
	market.Run
	cmd  *exec.Cmd
	args []string // replayable launch, not a transient Docker attach command
	done chan struct{}
}

func (d *device) shutdown() {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	d.stop()
}

func (d *device) stop() {
	d.mu.Lock()
	c := d.child
	d.child = nil
	d.mu.Unlock()
	if c == nil {
		return
	}
	// Standalone engine bundles can have a launcher and a separate worker.
	if err := syscall.Kill(-c.cmd.Process.Pid, syscall.SIGTERM); err != nil {
		c.cmd.Process.Kill()
	}
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
		<-c.done
	}
}

func weightAlias(f market.File) string {
	name := filepath.Base(f.Name)
	if f.Format == "" {
		name = strings.TrimSuffix(name, filepath.Ext(name))
	}
	return name + "-" + f.SHA256[:8]
}

func weightPath(dir string, f market.File) string {
	if f.Format == "" {
		return filepath.Join(dir, "model.gguf")
	}
	// Directory-based servers use the directory name as their API model ID.
	return filepath.Join(dir, weightAlias(f))
}

func (a *Agent) switchModel(ctx context.Context, in market.Change) error {
	stock, err := a.inventory()
	if err != nil {
		return err
	}
	old := stock.Run
	if old != nil && old.ID != in.Run || old == nil && (in.Run != "" || in.Action == "stop") {
		return errors.New("what's running has changed; review it before trying again")
	}
	if in.Action == "stop" {
		a.yard.stop()
		return nil
	}
	if !slices.Contains(stock.Engines, in.Engine) {
		return errors.New("push a compatible engine to this machine first")
	}
	at := slices.IndexFunc(stock.Models, func(f market.File) bool { return f.SHA256 == in.Model })
	if at < 0 {
		return errors.New("download the model to this machine first")
	}
	f := stock.Models[at]
	e, _ := market.FindEngine(in.Engine)
	if !e.Supports(f) {
		return fmt.Errorf("choose weights in a format supported by %s", e.Name)
	}
	if e.AutoContext {
		in.Context = 0
	} else if in.Context < 512 || in.Context > 131072 {
		return errors.New("choose a context between 512 and 131072 tokens")
	}
	if err := e.ValidateTuning(in.Tuning, f); err != nil {
		return err
	}
	root := a.o.MarketDir
	model := weightPath(filepath.Join(root, f.SHA256), f)
	if err := e.Preflight(ctx, root, model); err != nil {
		return err
	}
	var draft string
	if e.Name == "Splash" {
		i := slices.IndexFunc(stock.Models, func(w market.File) bool { return w.SHA256 == in.Draft && w.Format == "DFlash2" })
		if i < 0 {
			return errors.New("download and select the matching DFlash2 draft for Splash")
		}
		draft = weightPath(filepath.Join(root, in.Draft), stock.Models[i])
	} else if in.Draft != "" {
		return errors.New("only Splash uses a separate DFlash2 draft")
	}
	alias := weightAlias(f)
	next := market.Run{Engine: e.ID, Model: f.SHA256, Draft: in.Draft, Name: e.ModelID(alias), Context: in.Context, Tuning: in.Tuning}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Release memory only after the replacement has been staged and checked.
	a.yard.mu.Lock()
	previous := a.yard.child
	a.yard.mu.Unlock()
	a.yard.stop()
	if err := a.start(ctx, next, e, model, alias, draft); err != nil {
		if previous == nil {
			return err
		}
		// The previous command is known good and includes its original port.
		if restore := a.launch(previous.Run, previous.args); restore != nil {
			return fmt.Errorf("%w; could not restart the previous model: %v", err, restore)
		}
		if prev, _ := market.FindEngine(previous.Engine); prev.Name == "Ollama" || prev.Name == "oMLX" {
			if restore := a.waitForModel(context.WithoutCancel(ctx), previous.Run, prev); restore != nil {
				return fmt.Errorf("%w; could not reload the previous model: %v", err, restore)
			}
		}
		return fmt.Errorf("%w; restarted the previous model", err)
	}
	return nil
}

func (a *Agent) start(ctx context.Context, run market.Run, e market.Engine, model, alias, draft string) error {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	run.Port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	args := e.Command(filepath.Join(a.o.MarketDir, e.ID), model, alias, run.Port, run.Context)
	args = e.AppendTuning(args, run.Tuning)
	if draft != "" {
		args = append(args, "--draft-model", draft)
	}
	if err := a.launch(run, args); err != nil {
		return err
	}
	return a.waitForModel(ctx, run, e)
}

func (a *Agent) waitForModel(ctx context.Context, run market.Run, e market.Engine) error {
	// Discovery already tests a model before publishing it. Use the same result
	// rather than reporting success as soon as the OS accepts the executable.
	timeout := 5 * time.Minute
	if e.Image != "" {
		timeout = 20 * time.Minute
	} // first launch can compile GPU kernels
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	warmed := false
	for {
		a.yard.mu.Lock()
		c, failure := a.yard.child, a.yard.failed
		a.yard.mu.Unlock()
		if c == nil {
			return fmt.Errorf("engine stopped during startup: %s", failure)
		}
		a.mu.Lock()
		var server detect.Server
		for _, s := range a.servers {
			if s.Port == run.Port {
				server = s
				break
			}
		}
		a.mu.Unlock()
		if server.State == detect.Ready {
			// mlx-serve derives its API name from the weights.
			if e.Name == "mlx-serve" && len(server.Models) == 1 {
				run.Name = server.Models[0].ID
			}
			if slices.ContainsFunc(server.Models, func(m detect.Model) bool { return m.ID == run.Name && m.Loaded }) {
				a.yard.mu.Lock()
				c.Name = run.Name
				a.yard.mu.Unlock()
				return nil
			}
			if !warmed && (e.Name == "Ollama" || e.Name == "oMLX") && server.InGroup(c.cmd.Process.Pid) {
				if err := a.loadModel(ctx, run, e); err != nil {
					a.yard.stop()
					return err
				}
				warmed = true
			}
		}
		if server.State == detect.Failing || server.State == detect.NeedsKey {
			a.yard.stop()
			return errors.New(server.Why)
		}
		select {
		case <-ctx.Done():
			a.yard.stop()
			return fmt.Errorf("model did not become ready: %w", ctx.Err())
		case <-c.done:
		case <-tick.C:
		}
	}
}

func (a *Agent) launch(run market.Run, args []string) error {
	dir := filepath.Join(a.o.MarketDir, run.Engine)
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0700); err != nil {
		return err
	}
	run.ID = rand.Text()
	settings := []string{"HOME=" + home, "HF_HUB_OFFLINE=1", "TRANSFORMERS_OFFLINE=1", "PYTHONSAFEPATH=1", "PYTHONNOUSERSITE=1"}
	run.Command = detect.ShellCommand(slices.Concat([]string{"env"}, settings, args))
	var cmd *exec.Cmd
	var cleanup func()
	if engine, _ := market.FindEngine(run.Engine); engine.Image != "" {
		var err error
		cmd, cleanup, err = engine.CreateContainer(args)
		if err != nil {
			return err
		}
	} else {
		cmd = exec.Command(args[0], args[1:]...)
	}
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Never pass gateway credentials, service configuration or API keys to a child.
	cmd.Env = append(settings, "PATH=/usr/bin:/bin:/usr/sbin:/sbin")
	for _, name := range []string{"TMPDIR", "LANG", "CUDA_VISIBLE_DEVICES", "CUDA_HOME", "CUDA_PATH", "HIP_VISIBLE_DEVICES", "ROCR_VISIBLE_DEVICES"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	cmd.Stderr = os.Stderr
	d := &a.yard
	d.mu.Lock()
	defer d.mu.Unlock()
	var err error
	if d.closed {
		err = errors.New("agent shutting down")
	} else {
		err = cmd.Start()
	}
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		return err
	}
	c := &child{Run: run, cmd: cmd, args: args, done: make(chan struct{})}
	d.child, d.failed = c, ""
	go func() {
		err := cmd.Wait()
		if cleanup != nil {
			cleanup()
		}
		d.mu.Lock()
		if d.child == c {
			d.child = nil
			d.failed = "Engine exited. Check the agent log, available memory and model compatibility."
			if err != nil {
				d.failed = fmt.Sprintf("Engine exited (%v). Check the agent log, available memory and model compatibility.", err)
			}
		}
		d.mu.Unlock()
		close(c.done)
		select {
		case a.now <- struct{}{}:
		default:
		}
	}()
	return nil
}

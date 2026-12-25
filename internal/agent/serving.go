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
	if in.Context < 512 || in.Context > 131072 {
		return errors.New("choose a context between 512 and 131072 tokens")
	}
	if !slices.Contains(stock.Engines, in.Engine) {
		return errors.New("push a compatible engine to this machine first")
	}
	at := slices.IndexFunc(stock.Models, func(f market.File) bool { return f.SHA256 == in.Model })
	if at < 0 {
		return errors.New("download the model to this machine first")
	}
	f := stock.Models[at]
	name := filepath.Base(f.Name)
	alias := strings.TrimSuffix(name, filepath.Ext(name)) + "-" + f.SHA256[:8]
	e, _ := market.FindEngine(in.Engine)
	next := market.Run{Engine: e.ID, Model: f.SHA256, Name: e.ModelID(alias), Context: in.Context}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Release memory only after the replacement has been staged and checked.
	a.yard.mu.Lock()
	previous := a.yard.child
	a.yard.mu.Unlock()
	a.yard.stop()
	if err := a.start(ctx, next, alias); err != nil {
		if previous == nil {
			return err
		}
		// The previous command is known good and includes its original port.
		if restore := a.launch(previous.Run, previous.cmd.Args); restore != nil {
			return fmt.Errorf("%w; could not restart the previous model: %v", err, restore)
		}
		return fmt.Errorf("%w; restarted the previous model", err)
	}
	return nil
}

func (a *Agent) start(ctx context.Context, run market.Run, alias string) error {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	run.Port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	e, _ := market.FindEngine(run.Engine)
	root := a.o.MarketDir
	args := e.Command(filepath.Join(root, e.ID), filepath.Join(root, run.Model, "model.gguf"), alias, run.Port, run.Context)
	if err := a.launch(run, args); err != nil {
		return err
	}
	// Discovery already tests a model before publishing it. Use the same result
	// rather than reporting success as soon as the OS accepts the executable.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		a.yard.mu.Lock()
		c, failure := a.yard.child, a.yard.failed
		a.yard.mu.Unlock()
		if c == nil {
			return fmt.Errorf("engine stopped during startup: %s", failure)
		}
		a.mu.Lock()
		var why string
		ready := false
		for _, s := range a.servers {
			if s.Port != run.Port {
				continue
			}
			if s.State == detect.Failing || s.State == detect.NeedsKey {
				why = s.Why
			}
			ready = s.State == detect.Ready && slices.ContainsFunc(s.Models, func(m detect.Model) bool { return m.ID == run.Name && m.Loaded })
		}
		a.mu.Unlock()
		if ready {
			return nil
		}
		if why != "" {
			a.yard.stop()
			return errors.New(why)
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
	run.ID, run.Command = rand.Text(), detect.ShellCommand(args)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = filepath.Dir(args[0])
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Never pass gateway credentials, service configuration or API keys to a child.
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	for _, name := range []string{"HOME", "TMPDIR", "LANG", "CUDA_VISIBLE_DEVICES", "HIP_VISIBLE_DEVICES", "ROCR_VISIBLE_DEVICES"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	cmd.Stderr = os.Stderr
	d := &a.yard
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("agent shutting down")
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	c := &child{Run: run, cmd: cmd, done: make(chan struct{})}
	d.child, d.failed = c, ""
	go func() {
		err := cmd.Wait()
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

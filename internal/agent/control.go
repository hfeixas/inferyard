package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/market"
)

// RegisterServices is local consent, independent of installing arbitrary catalog
// builds. Only the agent reads the unit names, launch settings and log paths.
func (o *Options) RegisterServices(path, dir string) error {
	if o.Plain {
		return errors.New("--services requires a verified gateway; remove --plain")
	}
	if !filepath.IsAbs(path) {
		return errors.New("--services requires an absolute file path")
	}
	services, err := readServices(path)
	if err != nil {
		return fmt.Errorf("--services: %w", err)
	}
	o.services, o.serviceDir = services, dir
	return nil
}

// The registration is immutable. The device mutex protects the runtime state;
// device.change serializes all operator actions and automatic restarts.
type control struct {
	market.Service
	host               hostService
	pid                int
	busy               bool
	retryAt, lastRetry time.Time
	output             *startupLog
}

func (a *Agent) initServices() error {
	d := &a.yard
	if a.o.MarketDir != "" {
		data, err := os.ReadFile(a.launchPath())
		if err == nil {
			var saved market.Run
			if err := json.Unmarshal(data, &saved); err != nil {
				return fmt.Errorf("reading saved deployment: %w", err)
			}
			d.saved = &saved
			d.managed.describe(saved)
			d.managed.State, d.managed.Run = "stopped", rand.Text()
			d.managed.AutoRestart = a.recoveryEnabled("yard")
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	kind := "systemd"
	if runtime.GOOS == "darwin" {
		kind = "launchd"
	}
	for _, host := range a.o.services {
		id := fmt.Sprintf("unit-%x", sha256.Sum256([]byte(host.Unit)))
		s := &control{host: host, Service: market.Service{ID: id, Run: rand.Text(), Name: host.Name, Engine: kind,
			Port: host.Port, MemoryGiB: host.MemoryGiB, State: "starting", AutoRestart: a.recoveryEnabled(id)}}
		d.external = append(d.external, s)
	}
	return nil
}

func (s *control) describe(run market.Run) {
	e, _ := market.FindEngine(run.Engine)
	s.ID, s.Name, s.Port, s.Engine = "yard", run.Name, run.Port, e.Name
}

func (a *Agent) services() []market.Service {
	d := &a.yard
	d.mu.Lock()
	list := make([]market.Service, 0, len(d.external)+1)
	add := func(s *control) {
		v := s.Service
		if s.output != nil {
			v.Log = s.output.text()
		}
		list = append(list, v)
	}
	if d.managed.ID != "" {
		add(&d.managed)
	}
	for _, s := range d.external {
		add(s)
	}
	d.mu.Unlock()
	for i := range list {
		v := &list[i]
		if v.Active && (v.State == "running" || v.State == "ready") {
			v.State = "running"
			if server, ok := a.serverAt(v.Port); ok {
				switch server.State {
				case detect.Ready:
					v.State = "ready"
				case detect.Failing, detect.NeedsKey:
					v.State, v.Failure = "failed", server.Why
				}
			}
		}
	}
	return list
}

func (a *Agent) serverAt(port int) (detect.Server, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, s := range a.servers {
		if s.Port == port {
			return s, true
		}
	}
	return detect.Server{}, false
}

func (a *Agent) launchPath() string { return filepath.Join(a.o.MarketDir, "last-run.json") }

func (a *Agent) saveLaunch(run market.Run) error {
	// Never interpret persisted command text or restore a process ID. Rebuild
	// from the verified catalog and installed digests on every start.
	run.ID, run.Command = "", ""
	data, err := json.Marshal(run)
	if err != nil {
		return err
	}
	path := a.launchPath()
	tmp, err := os.CreateTemp(a.o.MarketDir, ".launch-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	a.yard.mu.Lock()
	a.yard.saved = &run
	a.yard.mu.Unlock()
	return nil
}

func (a *Agent) forgetLaunch() error {
	if err := a.setRecovery("yard", false); err != nil {
		return err
	}
	if err := os.Remove(a.launchPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	a.yard.mu.Lock()
	a.yard.saved, a.yard.managed = nil, control{}
	a.yard.mu.Unlock()
	return nil
}

func (a *Agent) recoveryPath(id string) string {
	dir := a.o.serviceDir
	if id == "yard" {
		dir = a.o.MarketDir
	}
	return filepath.Join(dir, "recover-"+id)
}

func (a *Agent) recoveryEnabled(id string) bool {
	_, err := os.Stat(a.recoveryPath(id))
	return err == nil
}

func (a *Agent) setRecovery(id string, enable bool) error {
	path := a.recoveryPath(id)
	if enable {
		return os.WriteFile(path, nil, 0600)
	}
	if err := os.Remove(path); !os.IsNotExist(err) {
		return err
	}
	return nil
}

// An intentional stop never calls exited. One delayed retry per crash, with a
// cooldown so bad weights or a memory watchdog cannot cause a restart loop.
func (s *control) exited(reason string, now time.Time) {
	s.Active, s.State, s.Failure, s.Run = false, "failed", reason, rand.Text()
	if s.AutoRestart && !s.busy && now.Sub(s.lastRetry) >= 10*time.Minute {
		s.retryAt = now.Add(30 * time.Second)
		s.Failure += " Retrying in 30 seconds."
	}
}

func (a *Agent) watchServices(ctx context.Context) {
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	d := &a.yard
	for ctx.Err() == nil {
		for _, s := range d.external {
			a.observe(ctx, s)
			a.recoverService(ctx, s)
		}
		a.recoverService(ctx, &d.managed)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *Agent) observe(ctx context.Context, s *control) {
	d := &a.yard
	d.mu.Lock()
	rev, busy := s.Run, s.busy
	d.mu.Unlock()
	if busy {
		return
	}
	pid, failure, err := s.host.status(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	if rev != s.Run || s.busy {
		return
	}
	if err != nil {
		s.State, s.Failure = "failed", err.Error()
		return
	}
	if pid != s.pid || s.State == "starting" || s.State == "failed" && s.Active {
		was := s.Active
		s.pid, s.Active, s.Run = pid, pid != 0, rand.Text()
		s.State, s.Failure, s.retryAt = "stopped", "", time.Time{}
		if s.Active {
			s.State = "running"
		} else if was && failure != "" {
			s.exited(failure, time.Now())
		} else if failure != "" {
			s.State, s.Failure = "failed", failure
		}
	}
}

func (a *Agent) recoverService(ctx context.Context, s *control) {
	d := &a.yard
	d.mu.Lock()
	if s.retryAt.IsZero() || time.Now().Before(s.retryAt) || !d.change.TryLock() {
		d.mu.Unlock()
		return
	}
	in := market.Change{Action: "start", Service: s.ID, Run: s.Run}
	s.retryAt, s.lastRetry = time.Time{}, time.Now()
	d.mu.Unlock()
	defer d.change.Unlock()
	if err := a.controlService(ctx, in, true); err != nil {
		d.mu.Lock()
		s.Failure = "Automatic restart failed: " + err.Error()
		d.mu.Unlock()
	}
}

func (a *Agent) controlService(ctx context.Context, in market.Change, automatic bool) error {
	d := &a.yard
	d.mu.Lock()
	s := &d.managed
	for _, ext := range d.external {
		if ext.ID == in.Service {
			s = ext
			break
		}
	}
	if s.ID == "" || s.ID != in.Service || s.Run != in.Run || d.closed {
		d.mu.Unlock()
		return errors.New("service is no longer registered or has changed; refresh before trying again")
	}
	if in.Action == "recovery" {
		defer d.mu.Unlock()
		if err := a.setRecovery(s.ID, in.AutoRestart); err != nil {
			return err
		}
		s.AutoRestart = in.AutoRestart
		if !in.AutoRestart && !s.retryAt.IsZero() {
			s.retryAt, s.Failure = time.Time{}, "Automatic retry cancelled."
		}
		return nil
	}
	if !(in.Action == "start" && !s.Active || in.Action == "stop" && s.Active || in.Action == "restart") {
		d.mu.Unlock()
		return errors.New("invalid action for the current service state")
	}
	if !automatic {
		s.lastRetry = time.Time{}
	}
	s.retryAt = time.Time{}
	if s == &d.managed {
		saved := d.saved
		if !s.Active {
			in.Run = ""
		}
		d.mu.Unlock()
		if saved == nil {
			return errors.New("no saved deployment; serve a model first")
		}
		if in.Action != "stop" {
			in.Engine, in.Model, in.Draft, in.Context, in.Tuning = saved.Engine, saved.Model, saved.Draft, saved.Context, saved.Tuning
		}
		return a.switchModel(ctx, in)
	}
	s.busy = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		s.busy = false
		d.mu.Unlock()
	}()
	return a.changeHost(ctx, s, in.Action)
}

func admit(ctx context.Context, required int64) error {
	available, err := availableRAM(ctx)
	if err != nil {
		return fmt.Errorf("cannot check available memory: %w", err)
	}
	return checkRAM(available, required)
}

func (a *Agent) changeHost(ctx context.Context, s *control, action string) (err error) {
	d := &a.yard
	host := s.host
	pid, _, err := host.status(ctx)
	if err != nil {
		return err
	}
	if pid != s.pid {
		return errors.New("the service changed outside Yard; refresh before trying again")
	}
	d.mu.Lock()
	s.State, s.Failure, s.output = "starting", "", &startupLog{}
	if pid != 0 {
		s.State = "stopping"
	}
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		s.pid, s.Active, s.Run = pid, pid != 0, rand.Text()
		s.State = "stopped"
		if pid != 0 {
			s.State = "running"
		}
		if err != nil {
			s.State, s.Failure = "failed", err.Error()
		}
	}()
	if pid != 0 {
		if action == "restart" {
			// A pressured machine must not lose a working server on restart.
			if _, err := availableRAM(ctx); err != nil {
				return err
			}
		}
		s.output.event("Stopping service")
		if err := host.stop(ctx); err != nil {
			return err
		}
		pid = 0
		a.clearPort(host.Port)
		if action == "stop" {
			s.output.event("Stopped")
			return nil
		}
	}
	d.mu.Lock()
	s.State = "starting"
	d.mu.Unlock()
	s.output.event("Checking memory and port")
	if err := admit(ctx, int64(host.MemoryGiB)<<30); err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", host.Port))
	if err != nil {
		return fmt.Errorf("port %d is unavailable; check for another server", host.Port)
	}
	listener.Close()
	a.clearPort(host.Port)
	from := logSize(host.Log)
	s.output.event("Starting service")
	if err := host.start(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	began := time.Now()
	for {
		s.output.readNew(host.Log, &from)
		current, failure, inspectErr := host.status(ctx)
		if inspectErr == nil {
			pid = current
			if pid == 0 && (failure != "" || time.Since(began) > 10*time.Second) {
				if failure == "" {
					failure = "Check the service configuration and startup log."
				}
				return fmt.Errorf("service stopped during startup: %s", failure)
			}
			if server, ok := a.serverAt(host.Port); pid != 0 && ok {
				if server.State == detect.Ready {
					s.output.event("Ready")
					return nil
				}
				if server.State == detect.NeedsKey || server.State == detect.Failing {
					return fmt.Errorf("service did not answer: %s", server.Why)
				}
			}
		} else if time.Since(began) > 10*time.Second {
			return inspectErr
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("stopped waiting for service readiness; check the service: %w", ctx.Err())
		case <-tick.C:
		}
	}
}

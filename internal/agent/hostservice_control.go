package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func (s hostService) status(ctx context.Context) (pid int, failure string, err error) {
	state, err := s.manage(ctx, "status")
	return state.pid, state.failure, err
}

func (s hostService) start(ctx context.Context) error {
	state, err := s.manage(ctx, "status")
	if err != nil {
		return err
	}
	if state.blocked != "" {
		return errors.New(state.blocked)
	}
	if state.pid != 0 {
		return errors.New("this service is already running")
	}
	_, err = s.manage(ctx, "start")
	return err
}

func (s hostService) stop(ctx context.Context) error {
	return stopService(ctx, s.manage)
}

// Never kill a discovered PID. A manager accepting the request isn't proof
// the process exited, especially with an asynchronous launchctl kill.
func stopService(ctx context.Context, manage func(context.Context, string) (serviceState, error)) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	current, err := manage(ctx, "status")
	if err != nil || current.pid == 0 {
		return err
	}
	if current.blocked != "" {
		return errors.New(current.blocked)
	}
	if _, err := manage(ctx, "stop"); err != nil {
		return err
	}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		next, err := manage(ctx, "status")
		if err != nil && err != errServiceChanging {
			return err
		}
		if err == nil {
			if next.pid == 0 {
				return nil
			}
			if next.pid != current.pid {
				return errors.New("another process has started for this service; check its restart policy")
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for the service to stop: %w", ctx.Err())
		case <-tick.C:
		}
	}
}

func launchTarget(unit string) string {
	return "gui/" + strconv.Itoa(os.Getuid()) + "/" + unit
}

func serviceCommand(ctx context.Context, goos, unit, action string) (*exec.Cmd, error) {
	if err := checkServiceUnit(goos, unit); err != nil {
		return nil, err
	}
	var cmd *exec.Cmd
	if goos == "darwin" {
		target := launchTarget(unit)
		switch action {
		case "status":
			cmd = exec.CommandContext(ctx, "/bin/launchctl", "print", target)
		case "start":
			cmd = exec.CommandContext(ctx, "/bin/launchctl", "kickstart", target)
		case "stop":
			cmd = exec.CommandContext(ctx, "/bin/launchctl", "kill", "SIGTERM", target)
		default:
			return nil, errors.New("unknown service action")
		}
		cmd.Env = []string{"LC_ALL=C"}
	} else {
		args := []string{"--user", "--no-pager", "--no-ask-password"}
		switch action {
		case "status":
			args = append(args, "show", "--property=Id,LoadState,ActiveState,MainPID,Result,ExecMainStatus")
		case "start":
			// Yard tracks readiness itself; don't wait here for Type=notify.
			args = append(args, "--job-mode=fail", "--no-block", "start")
		case "stop":
			args = append(args, "--job-mode=fail", "stop")
		default:
			return nil, errors.New("unknown service action")
		}
		cmd = exec.CommandContext(ctx, "/usr/bin/systemctl", append(args, "--", unit)...)
		dir := os.Getenv("XDG_RUNTIME_DIR")
		if dir == "" {
			dir = "/run/user/" + strconv.Itoa(os.Getuid())
		}
		cmd.Env = []string{"LC_ALL=C", "XDG_RUNTIME_DIR=" + dir}
	}
	cmd.WaitDelay = time.Second
	return cmd, nil
}

// launchctl print can include the entire service environment. Bound it in
// memory and never relay manager output (including stderr), even on failure.
type serviceOutput struct{ text strings.Builder }

func (o *serviceOutput) Write(p []byte) (int, error) {
	if o.text.Len()+len(p) > 1<<20 {
		return 0, errors.New("service status too large")
	}
	return o.text.Write(p)
}

func (s hostService) manage(ctx context.Context, action string) (serviceState, error) {
	limit := 2 * time.Minute
	if action == "status" {
		limit = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd, err := serviceCommand(ctx, runtime.GOOS, s.Unit, action)
	if err != nil {
		return serviceState{}, err
	}
	var out serviceOutput
	if action == "status" {
		cmd.Stdout = &out
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return serviceState{}, ctx.Err()
		}
		if action == "status" {
			return serviceState{}, errors.New("cannot inspect the service; check its installation and the agent's user session")
		}
		return serviceState{}, fmt.Errorf("the user service manager could not %s this service; check its logs and permissions", action)
	}
	if action != "status" {
		return serviceState{}, nil
	}
	if runtime.GOOS == "darwin" {
		return launchState(launchTarget(s.Unit), out.text.String())
	}
	return systemdState(s.Unit, out.text.String())
}

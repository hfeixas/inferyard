package agent

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type serviceState struct {
	pid     int
	failure string // last unsuccessful exit, only when stopped
	blocked string // inspectable but not safe to control
}

var (
	errServiceChanging = errors.New("the service is changing state; check again shortly")
	errServiceStatus   = errors.New("the service manager did not report a usable service status")
)

// launchctl also prints nested jobs, arguments and environment variables.
// Accept only fields exactly one tab below this specific LaunchAgent.
func launchState(target, text string) (serviceState, error) {
	body, ok := strings.CutPrefix(text, target+" = {\n")
	if !ok || !strings.HasSuffix(strings.TrimSpace(body), "\n}") {
		return serviceState{}, errServiceStatus
	}
	fields := make(map[string]string)
	for line := range strings.Lines(body) {
		key, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " = ")
		switch key {
		case "\ttype", "\tstate", "\tpid", "\tproperties", "\tlast exit code", "\tlast terminating signal":
			if _, exists := fields[key]; exists {
				return serviceState{}, errServiceStatus
			}
			fields[key] = value
		}
	}
	if fields["\ttype"] != "LaunchAgent" {
		return serviceState{}, errServiceStatus
	}
	var s serviceState
	props := fields["\tproperties"]
	if props == "" {
		s.blocked = "launchd did not report the service's restart policy"
	} else if strings.Contains(strings.ToLower(props), "keepalive") {
		s.blocked = "turn off KeepAlive in this LaunchAgent before controlling it from Yard"
	}
	switch fields["\tstate"] {
	case "running":
		return s.running(fields["\tpid"])
	case "not running", "exited":
		if pid, exists := fields["\tpid"]; exists && pid != "0" {
			return serviceState{}, errServiceStatus
		}
		if signal := fields["\tlast terminating signal"]; signal != "" {
			// Typical form is "Killed: 9". Never pass through the description.
			if _, n, ok := strings.Cut(signal, ":"); ok {
				signal = strings.TrimSpace(n)
			}
			s.failure = exitReason("signal", signal)
		} else if code := fields["\tlast exit code"]; code != "" && code != "0" && code != "(never exited)" {
			code, _, _ = strings.Cut(code, ":")
			s.failure = exitReason("exit code", code)
		}
		return s, nil
	case "spawn scheduled", "waiting", "starting", "terminating", "exiting":
		return serviceState{}, errServiceChanging
	default:
		return serviceState{}, errServiceStatus
	}
}

func systemdState(unit, text string) (serviceState, error) {
	fields := make(map[string]string)
	for line := range strings.Lines(text) {
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		if _, exists := fields[key]; !ok || exists {
			return serviceState{}, errServiceStatus
		}
		fields[key] = value
	}
	if fields["Id"] != unit || fields["LoadState"] != "loaded" {
		return serviceState{}, errors.New("install the systemd user service and register its actual name, not an alias")
	}
	var s serviceState
	switch fields["ActiveState"] {
	case "activating":
		// A Type=notify service can spend minutes loading a model after
		// systemd has already assigned it a main process.
		if fields["MainPID"] == "0" {
			return s, errServiceChanging
		}
		fallthrough
	case "active", "reloading", "refreshing":
		return s.running(fields["MainPID"])
	case "inactive", "failed":
		if fields["MainPID"] != "0" {
			return s, errServiceStatus
		}
		switch result := fields["Result"]; result {
		case "success":
			if fields["ActiveState"] == "failed" {
				s.failure = "The service failed."
			}
		case "exit-code":
			s.failure = exitReason("exit code", fields["ExecMainStatus"])
		case "signal", "core-dump":
			s.failure = exitReason("signal", fields["ExecMainStatus"])
		case "oom-kill":
			s.failure = "The service was killed for running out of memory."
		case "timeout", "watchdog", "start-limit-hit", "resources", "protocol":
			s.failure = fmt.Sprintf("The service failed (%s).", result)
		default:
			s.failure = "The service failed. Check its logs for details."
		}
		return s, nil
 	case "deactivating", "maintenance":
		return s, errServiceChanging
	default:
		return s, errServiceStatus
	}
}

func (s serviceState) running(value string) (serviceState, error) {
	pid, err := strconv.Atoi(value)
	if err != nil || pid <= 1 || pid == os.Getpid() {
		return serviceState{}, errServiceStatus
	}
	s.pid = pid
	return s, nil
}

func exitReason(kind, value string) string {
	if n, err := strconv.ParseUint(value, 10, 8); err == nil && n > 0 {
		return fmt.Sprintf("The service stopped (%s %d).", kind, n)
	}
	return "The service stopped unexpectedly. Check its logs for details."
}

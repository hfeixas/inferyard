package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestHostServiceRegistration(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no user service manager")
	}
	if services, err := readServices(""); err != nil || len(services) != 0 {
		t.Fatalf("unconfigured: %v %v", services, err)
	}
	path := filepath.Join(t.TempDir(), "services.json")
	read := func(text string) ([]hostService, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return readServices(path)
	}
	unit := "org.example.models.chat"
	if runtime.GOOS == "linux" {
		unit = "studio@deepseek.service"
	}
	entry := `{"unit":"` + unit + `","name":"Studio","port":8300,"memoryGiB":256,"log":"/tmp/studio.log"}`
	good := "[" + entry + "]"
	want := hostService{Unit: unit, Name: "Studio", Port: 8300, MemoryGiB: 256, Log: "/tmp/studio.log"}
	if got, err := read(good); err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("registration: %v %v", got, err)
	}
	var entries []string
	for i := range 33 {
		entries = append(entries, fmt.Sprintf(`{"unit":"model%d.service","name":"Model %d","port":%d,"memoryGiB":1}`, i, i, 9000+i))
	}
	if _, err := read("[" + strings.Join(entries[:32], ",") + "]"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"", "null", "[null]", entry, good + " []", good + " junk", good[:len(good)-1],
		"[" + strings.Join(entries, ",") + "]",
		"[" + entry + "," + strings.Replace(entry, unit, "other.service", 1) + "]",
		"[" + entry + "," + strings.Replace(entry, "8300", "8301", 1) + "]",
		strings.Replace(good, `"port"`, `"unit":"other.service","port"`, 1),
		strings.Replace(good, `"port"`, `"Port"`, 1),
		strings.Replace(good, `"port"`, `"command":"private","port"`, 1),
		strings.Replace(good, "8300", "65536", 1), strings.Replace(good, "8300", "0", 1),
		strings.Replace(good, "256", "65537", 1), strings.Replace(good, "256", "0", 1),
		strings.Replace(good, "Studio", "  ", 1), strings.Replace(good, "/tmp/", "../", 1),
		strings.Replace(good, `"/tmp/studio.log"`, "null", 1),
	} {
		if got, err := read(bad); err == nil || got != nil || strings.Contains(err.Error(), "private") {
			t.Errorf("invalid file %q returned %+v, %v", bad, got, err)
		}
	}
}

// Construct commands only. No test contacts the user's service manager.
func TestHostServiceCommandBoundaries(t *testing.T) {
	t.Setenv("INFERYARD_JOIN", "private")
	for _, goos := range []string{"darwin", "linux"} {
		for _, unit := range []string{"", "/tmp/a.service", "../a.service", "-a.service", "--all.service", "a*.service", "a?.service", "[ab].service", "x y.service", `a\x2fb.service`, "dev.inferyard.agent", "dev.inferyard.gateway", "inferyard-agent.service", "inferyard-gateway.service"} {
			if _, err := serviceCommand(t.Context(), goos, unit, "stop"); err == nil {
				t.Errorf("%s accepted %q", goos, unit)
			}
		}
	}
	for _, unit := range []string{"model", ".service", "model@.service", "model.timer", "model.socket"} {
		if err := checkServiceUnit("linux", unit); err == nil {
			t.Errorf("accepted %q", unit)
		}
	}
	for _, action := range []string{"start", "stop", "status"} {
		cmd, err := serviceCommand(t.Context(), "linux", "model@a.service", action)
		if err != nil || !slices.Contains(cmd.Args, "--user") || cmd.Args[len(cmd.Args)-1] != "model@a.service" || cmd.Env == nil || strings.Contains(strings.Join(cmd.Env, " "), "private") {
			t.Fatalf("unsafe systemctl %s command", action)
		}
		cmd, err = serviceCommand(t.Context(), "darwin", "local.model", action)
		if err != nil || cmd.Path != "/bin/launchctl" || cmd.Args[len(cmd.Args)-1] != "gui/"+strconv.Itoa(os.Getuid())+"/local.model" || slices.Contains(cmd.Args, "-k") || cmd.Env == nil || strings.Contains(strings.Join(cmd.Env, " "), "private") {
			t.Fatalf("unsafe launchctl %s command", action)
		}
	}
}

func TestHostServiceLaunchState(t *testing.T) {
	const target = "gui/501/local.model"
	print := func(fields string) (serviceState, error) {
		return launchState(target, target+" = {\n\ttype = LaunchAgent\n\tenvironment = {\n\t\tpid = 123\n\t\tKEY => private\n\t}\n"+fields+"\n}")
	}
	pid := os.Getpid() + 1
	running := fmt.Sprintf("\tstate = running\n\tpid = %d\n\tlast exit code = 3\n\tproperties = keepalive | runatload", pid)
	if s, err := print(running); err != nil || s.pid != pid || s.failure != "" || s.blocked == "" {
		t.Fatalf("running: %+v %v", s, err)
	}
	if s, err := print("\tstate = not running\n\tlast terminating signal = private: 9\n\tproperties = runatload | inferred program"); err != nil || s.pid != 0 || !strings.Contains(s.failure, "signal 9") || strings.Contains(s.failure, "private") || s.blocked != "" {
		t.Fatalf("stopped: %+v %v", s, err)
	}
	for _, fields := range []string{"\tstate = running", "\tstate = spawn scheduled", "\tstate = not running\n\tpid = 99", running + "\n\tpid = 99"} {
		if s, err := print(fields); err == nil || s.pid != 0 || strings.Contains(err.Error(), "private") {
			t.Errorf("unsafe status %+v %v", s, err)
		}
	}
}

func TestHostServiceSystemdState(t *testing.T) {
	const unit = "studio.service"
	const show = "Id=studio.service\nLoadState=loaded\nActiveState=failed\nMainPID=0\nResult=exit-code\nExecMainStatus=78\n"
	pid := os.Getpid() + 1
	starting := strings.NewReplacer("failed", "activating", "PID=0", "PID="+strconv.Itoa(pid)).Replace(show)
	if s, err := systemdState(unit, starting); err != nil || s.pid != pid || s.failure != "" {
		t.Fatalf("loading with a stale exit code: %+v %v", s, err)
	}
	if s, err := systemdState(unit, show); err != nil || s.pid != 0 || !strings.Contains(s.failure, "exit code 78") {
		t.Fatalf("failed: %+v %v", s, err)
	}
	if s, err := systemdState(unit, strings.Replace(show, "exit-code", "private", 1)); err != nil || s.failure == "" || strings.Contains(s.failure, "private") {
		t.Fatalf("unsafe failure: %+v %v", s, err)
	}
	for _, text := range []string{"", strings.Replace(show, unit, "inferyard-agent.service", 1), strings.Replace(show, "loaded", "not-found", 1), strings.Replace(show, "failed", "active", 1), strings.Replace(show, "failed", "activating", 1), strings.Replace(show, "PID=0", "PID=23", 1)} {
		if s, err := systemdState(unit, text); err == nil || s.pid != 0 {
			t.Errorf("unsafe status %+v %v", s, err)
		}
	}
}

func TestHostServiceStop(t *testing.T) {
	for _, initial := range []serviceState{{blocked: "KeepAlive", pid: 42}, {}} {
		err := stopService(t.Context(), func(_ context.Context, action string) (serviceState, error) {
			if action != "status" {
				t.Fatalf("sent %q to a service that cannot be stopped safely", action)
			}
			return initial, nil
		})
		if (err != nil) != (initial.blocked != "") {
			t.Errorf("unexpected result: %v", err)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		for _, finalPID := range []int{0, 41, 42} {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			stops, polls := 0, 0
			err := stopService(ctx, func(ctx context.Context, action string) (serviceState, error) {
				if action == "stop" {
					stops++
					return serviceState{}, nil
				}
				polls++
				switch polls {
				case 1:
					return serviceState{pid: 41}, nil
				case 2:
					return serviceState{}, errServiceChanging
				default:
					return serviceState{pid: finalPID}, ctx.Err()
				}
			})
			cancel()
			if stops != 1 || polls < 3 || (err == nil) != (finalPID == 0) || errors.Is(err, context.DeadlineExceeded) != (finalPID == 41) {
				t.Fatalf("after stop pid=%d: stops=%d polls=%d err=%v", finalPID, stops, polls, err)
			}
		}
	})
}

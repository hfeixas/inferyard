package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// service is how the gateway or the agent runs in the background: launchd's on a Mac, systemd's on Linux.
type service struct {
	kind string // gateway or agent
	exe  string
	args []string
	home string
	root bool
}

func (s service) label() string { return "dev.inferyard." + s.kind }

func (s service) path() string {
	switch {
	case runtime.GOOS == "darwin":
		return filepath.Join(s.home, "Library", "LaunchAgents", s.label()+".plist")
	case s.root:
		return "/etc/systemd/system/inferyard-" + s.kind + ".service"
	default:
		return filepath.Join(s.home, ".config", "systemd", "user", "inferyard-"+s.kind+".service")
	}
}

// socket is the unit that has systemd hold the gateway's port, so that whoever connects while the program is being replaced
// waits a moment instead of being refused. FreeBind lets it listen on the address of a network that isn't up yet. It is "" when
// there is none: for an agent, or an address that systemd can't take.
func (s service) socket() string {
	if runtime.GOOS != "linux" || s.kind != "gateway" {
		return ""
	}
	host, port, err := net.SplitHostPort(parseGateway(s.args).listen)
	if n, wrong := strconv.Atoi(port); err != nil || wrong != nil || n == 0 || (host != "" && net.ParseIP(host) == nil) {
		return ""
	}
	at := port
	if host != "" {
		at = net.JoinHostPort(host, port)
	}
	return `[Unit]
Description=Inferyard gateway's port

[Socket]
ListenStream=` + at + `
FreeBind=yes
Backlog=4096

[Install]
WantedBy=sockets.target
`
}

func (s service) socketPath() string { return strings.TrimSuffix(s.path(), ".service") + ".socket" }

func (s service) log() string { return filepath.Join(s.home, ".inferyard", s.kind+".log") }

func (s service) plist() string {
	text := func(v string) string {
		var b strings.Builder
		xml.EscapeText(&b, []byte(v))
		return "<string>" + b.String() + "</string>"
	}
	var args strings.Builder
	for _, a := range append([]string{s.exe, s.kind}, s.args...) {
		args.WriteString("\n    " + text(a))
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>` + text(s.label()) + `
  <key>ProgramArguments</key>
  <array>` + args.String() + `
  </array>
  <key>EnvironmentVariables</key>
  <dict><key>` + keeping + `</key><string>1</string></dict>
  <key>AbandonProcessGroup</key><true/>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
  <key>StandardOutPath</key>` + text(s.log()) + `
  <key>StandardErrorPath</key>` + text(s.log()) + `
</dict>
</plist>
`
}

func (s service) unit() string {
	quote := func(v string) string {
		v = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`).Replace(v)
		if strings.ContainsAny(v, " \t'\"") {
			return `"` + v + `"`
		}
		return v
	}
	args := make([]string, 0, len(s.args)+2)
	for _, a := range append([]string{s.exe, s.kind}, s.args...) {
		args = append(args, quote(a))
	}
	wanted := "default.target"
	if s.root {
		wanted = "multi-user.target"
	}
	return `[Unit]
Description=Inferyard ` + s.kind + `
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=0

[Service]
# What is stopped is only the keeper. The process behind it finishes the answers under way, beside the next one.
Environment=` + keeping + `=1
KillMode=process
ExecStart=` + strings.Join(args, " ") + `
Restart=always
RestartSec=1

[Install]
WantedBy=` + wanted + "\n"
}

func newService(kind string, args []string) (service, error) {
	if kind != "gateway" && kind != "agent" {
		return service{}, errors.New("say which: gateway or agent")
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return service{}, errors.New("only on Linux and a Mac")
	}
	exe, err := os.Executable()
	if err != nil {
		return service{}, err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return service{}, err
	}
	home, err := os.UserHomeDir()
	return service{kind, exe, args, home, runtime.GOOS == "linux" && os.Geteuid() == 0}, err
}

func install(ctx context.Context, args []string) error {
	show := len(args) > 0 && args[0] == "--print"
	if show {
		args = args[1:]
	}
	if len(args) == 0 {
		return errors.New("say which: gateway or agent")
	}
	kind := args[0]
	s, err := newService(kind, args[1:])
	if err != nil {
		return err
	}
	text := s.unit()
	if runtime.GOOS == "darwin" {
		text = s.plist()
	}
	if show {
		fmt.Print(text)
		if socket := s.socket(); socket != "" {
			fmt.Printf("\n# %s\n%s", filepath.Base(s.socketPath()), socket)
		}
		return nil
	}
	if _, err := exec.LookPath("systemctl"); err != nil && runtime.GOOS == "linux" {
		return fmt.Errorf("this machine doesn't use systemd. Have whatever starts its services run: %s", strings.Join(append([]string{s.exe, kind}, s.args...), " "))
	}
	// A service that can't start would only fail out of sight, so what would stop it is said here.
	if kind == "agent" {
		if _, _, err := agentOptions(s.args); err != nil {
			return err
		}
		if os.Getenv("INFERYARD_JOIN") != "" && !strings.Contains(strings.Join(s.args, " "), "-token-file") {
			return errors.New("a service doesn't see INFERYARD_JOIN: give the join key with --token-file")
		}
	} else if fresh, err := firstStart(s.args); err != nil {
		return err
	} else if fresh != "" {
		fmt.Print(fresh)
	}
	os.MkdirAll(filepath.Dir(s.log()), 0o700)
	if err := os.MkdirAll(filepath.Dir(s.path()), 0o755); err != nil {
		return err
	}
	_, before := os.Stat(s.path())
	if err := os.WriteFile(s.path(), []byte(text), 0o600); err != nil {
		return err
	}
	if err := s.start(ctx); err != nil {
		if before != nil { // leave nothing behind that wasn't there
			s.stop(ctx)
			s.remove()
		}
		return err
	}
	fmt.Printf("The %s is running, and starts by itself from now on.\n  Service  %s\n", kind, s.path())
	if runtime.GOOS == "darwin" {
		fmt.Printf("  Log      %s\n", s.log())
	} else {
		user := " --user"
		if s.root {
			user = ""
		}
		fmt.Printf("  Log      journalctl%s -u inferyard-%s\n", user, kind)
		if !s.root {
			fmt.Println("\nTo keep it running while you are signed out: sudo loginctl enable-linger $USER")
		}
	}
	return nil
}

func uninstall(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("say which: gateway or agent")
	}
	s, err := newService(args[0], nil)
	if err != nil {
		return err
	}
	if _, err := os.Stat(s.path()); err != nil {
		return fmt.Errorf("the %s isn't installed here", s.kind)
	}
	s.stop(ctx)
	if err := s.remove(); err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		s.systemctl(ctx, "daemon-reload")
	}
	fmt.Printf("The %s is stopped and no longer starts by itself. Its settings are still in %s.\n", s.kind, dataDir(s.kind))
	return nil
}

func (s service) systemctl(ctx context.Context, args ...string) error {
	if !s.root {
		args = append([]string{"--user"}, args...)
	}
	return run(ctx, "systemctl", args...)
}

func (s service) domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

func (s service) start(ctx context.Context) error {
	if runtime.GOOS == "linux" {
		unit, socket := "inferyard-"+s.kind+".service", "inferyard-"+s.kind+".socket"
		text, err := os.ReadFile(s.socketPath())
		if s.socket() != string(text) || err != nil && s.socket() != "" { // the port changes hands, so for once it is let go of
			s.systemctl(ctx, "disable", "--now", socket)
			s.systemctl(ctx, "stop", unit)
			os.Remove(s.socketPath())
			if s.socket() != "" {
				if err := os.WriteFile(s.socketPath(), []byte(s.socket()), 0o600); err != nil {
					return err
				}
			}
		}
		if err := s.systemctl(ctx, "daemon-reload"); err != nil {
			return err
		}
		if s.socket() != "" {
			if err := s.systemctl(ctx, "enable", "--now", socket); err != nil {
				return err
			}
		}
		if err := s.systemctl(ctx, "enable", unit); err != nil {
			return err
		}
		return s.systemctl(ctx, "restart", unit)
	}
	s.stop(ctx)
	var err error
	for range 20 { // launchd takes a moment to let go of the one before
		if err = run(ctx, "launchctl", "bootstrap", s.domain(), s.path()); err == nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return err
}

func (s service) remove() error {
	if runtime.GOOS == "linux" {
		os.Remove(s.socketPath())
	}
	return os.Remove(s.path())
}

func (s service) stop(ctx context.Context) {
	if runtime.GOOS == "linux" {
		if _, err := os.Stat(s.socketPath()); err == nil {
			s.systemctl(ctx, "disable", "--now", "inferyard-"+s.kind+".socket")
		}
		s.systemctl(ctx, "disable", "--now", "inferyard-"+s.kind+".service")
	} else {
		run(ctx, "launchctl", "bootout", s.domain()+"/"+s.label())
	}
}

func run(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

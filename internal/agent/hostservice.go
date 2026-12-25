package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// hostService is an allowlist entry from the agent owner's local file, never
// from discovery or a request. The user must already have installed the unit
// or loaded the LaunchAgent in their graphical login session.
type hostService struct {
	Unit      string `json:"unit"`
	Name      string `json:"name"`
	Port      int    `json:"port"`
	MemoryGiB int    `json:"memoryGiB"`
	Log       string `json:"log,omitempty"`
}

func readServices(path string) ([]hostService, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("opening the services file: %w", err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("the services file must be a regular file")
	}
	const limit = 256 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit || !utf8.Valid(data) {
		return nil, errors.New("use a UTF-8 services file up to 256 KiB")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if t, err := d.Token(); err != nil || t != json.Delim('[') {
		return nil, errors.New("the services file must contain a JSON array")
	}
	var services []hostService
	units, ports := map[string]bool{}, map[int]bool{}
	for d.More() {
		if len(services) == 32 {
			return nil, errors.New("register at most 32 services per agent")
		}
		s, err := decodeService(d)
		if err != nil {
			return nil, fmt.Errorf("service %d: %w", len(services)+1, err)
		}
		if units[s.Unit] || ports[s.Port] {
			return nil, fmt.Errorf("service %d: each unit and port must be unique", len(services)+1)
		}
		units[s.Unit], ports[s.Port] = true, true
		services = append(services, s)
	}
	if t, err := d.Token(); err != nil || t != json.Delim(']') {
		return nil, errors.New("incomplete JSON services array")
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the services array")
	}
	return services, nil
}

// A struct decode alone accepts case variants and silently overwrites duplicate
// keys. In an allowlist that could grant control over a different unit.
func decodeService(d *json.Decoder) (hostService, error) {
	var s hostService
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return s, errors.New("expected a JSON object")
	}
	fields := map[string]any{"unit": &s.Unit, "name": &s.Name, "port": &s.Port, "memoryGiB": &s.MemoryGiB, "log": &s.Log}
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		if err != nil || !ok || fields[key] == nil {
			return s, errors.New("use only unit, name, port, memoryGiB and optional log, each once")
		}
		if err := d.Decode(fields[key]); err != nil {
			return s, fmt.Errorf("invalid %s", key)
		}
		delete(fields, key)
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') {
		return s, errors.New("incomplete service definition")
	}
	if err := checkServiceUnit(runtime.GOOS, s.Unit); err != nil {
		return s, err
	}
	s.Name = strings.TrimSpace(s.Name)
	switch {
	case s.Name == "" || strings.IndexFunc(s.Name, unicode.IsControl) >= 0:
		return s, errors.New("provide a single-line service name")
	case s.Port < 1 || s.Port > 65535:
		return s, errors.New("port must be between 1 and 65535")
	case s.MemoryGiB < 1 || s.MemoryGiB > 65536:
		return s, errors.New("memoryGiB must be between 1 and 65536")
	case fields["log"] == nil && (!filepath.IsAbs(s.Log) || strings.IndexFunc(s.Log, unicode.IsControl) >= 0):
		return s, errors.New("log must be an absolute file path")
	}
	return s, nil
}

var serviceLabel = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func checkServiceUnit(goos, unit string) error {
	switch unit {
	case "dev.inferyard.agent", "dev.inferyard.gateway", "inferyard-agent.service", "inferyard-gateway.service":
		return errors.New("Inferyard cannot manage its own services")
	}
	if len(unit) > 255 || strings.Contains(unit, "..") {
		return errors.New("invalid service unit")
	}
	switch goos {
	case "darwin":
		if !serviceLabel.MatchString(unit) {
			return errors.New("use a bare launchd label, not a path or domain")
		}
	case "linux":
		base, service := strings.CutSuffix(unit, ".service")
		name, instance, template := strings.Cut(base, "@")
		if !service || !serviceLabel.MatchString(name) || template && !serviceLabel.MatchString(instance) {
			return errors.New("use a systemd user unit ending in .service, with an instance for templates")
		}
	default:
		return errors.New("registered services require macOS or Linux")
	}
	return nil
}

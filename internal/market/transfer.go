package market

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
)

// Change is the entire control vocabulary shared by the gateway and the agent.
// Neither an executable, a destination path nor arbitrary arguments cross this boundary.
type Change struct {
	Action      string `json:"action"`
	Engine      string `json:"engine,omitempty"`
	File        *File  `json:"file,omitempty"`
	Model       string `json:"model,omitempty"` // digest of installed weights or a snapshot manifest
	Draft       string `json:"draft,omitempty"`
	Context     int    `json:"context,omitempty"`
	Run         string `json:"run,omitempty"` // the exact serving instance being replaced or stopped
	Tuning      Tuning `json:"tuning,omitzero"`
	Service     string `json:"service,omitempty"` // local registration ID, never a unit name
	AutoRestart bool   `json:"autoRestart,omitempty"`
}

type Run struct {
	ID      string `json:"id"`
	Engine  string `json:"engine"`
	Model   string `json:"model"`
	Draft   string `json:"draft,omitempty"`
	Name    string `json:"name"`
	Port    int    `json:"port"`
	Context int    `json:"context"`
	Command string `json:"command"`
	Tuning  Tuning `json:"tuning,omitzero"`
}

// Service is an administrator-only snapshot. It is not a routable server:
// only discovery can make a process available for inference.
type Service struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Engine      string `json:"engine"`
	Port        int    `json:"port"`
	Run         string `json:"run"`
	State       string `json:"state"`
	Active      bool   `json:"active"`
	AutoRestart bool   `json:"autoRestart"`
	MemoryGiB   int    `json:"memoryGiB"`
	Failure     string `json:"failure,omitempty"`
	Log         string `json:"log,omitempty"`
}

type Device struct {
	Enabled  bool      `json:"enabled"`
	Engines  []string  `json:"engines"`
	Models   []File    `json:"models"`
	Run      *Run      `json:"run,omitempty"`
	Failure  string    `json:"failure,omitempty"`
	Saved    *Run      `json:"saved,omitempty"`
	Services []Service `json:"services"`
}

// Receive only writes a staging file. The caller promotes it after all checks pass.
func Receive(path string, src io.Reader, size int64, digest string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, h), io.LimitReader(src, size+1))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if n != size {
		return fmt.Errorf("incomplete or oversized download: got %d bytes, expected %d", n, size)
	}
	if hex.EncodeToString(h.Sum(nil)) != digest {
		return errors.New("SHA-256 mismatch; the download was discarded")
	}
	return nil
}

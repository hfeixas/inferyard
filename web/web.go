// Package web holds the gateway's pages, built into the program.
package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
)

//go:embed dist
var Files embed.FS

// Version changes whenever the pages do, so that one left open knows to load itself again.
var Version = func() string {
	h := sha256.New()
	fs.WalkDir(Files, ".", func(path string, f fs.DirEntry, err error) error {
		if err == nil && !f.IsDir() {
			data, _ := Files.ReadFile(path)
			h.Write([]byte(path))
			h.Write(data)
		}
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)[:6])
}()

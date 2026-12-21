// Package web holds the gateway's pages, built into the program.
package web

import "embed"

//go:embed dist
var Files embed.FS

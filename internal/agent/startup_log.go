package agent

import (
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"syscall"
)

// Keep output only while a server starts. No request-time logs or credentials
// belong in device reports. External logs are opted in locally, from EOF.
const startupLimit = 8192

type startupLog struct {
	mu     sync.Mutex
	data   []byte
	closed bool
}

func (l *startupLog) Write(buf []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(buf)
	if !l.closed {
		if n >= startupLimit {
			l.data = append(l.data[:0], buf[n-startupLimit:]...)
		} else {
			if drop := len(l.data) + n - startupLimit; drop > 0 {
				l.data = l.data[drop:]
			}
			l.data = append(l.data, buf...)
		}
	}
	return n, nil
}

func (l *startupLog) event(message string) { io.WriteString(l, "[Yard] "+message+"\n") }

func (l *startupLog) finish() {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
}

var privateLine = regexp.MustCompile(`(?i)(authorization|bearer\s|password|passwd|cookie|credential|secret|api[_ -]?key|access[_ -]?key|\btoken\b|[a-z]+_token|\b(?:iy_|hf_|sk-)|://[^/\s]*@|prompt["']?\s*[:=]|messages["']?\s*[:=])`)

func (l *startupLog) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var b strings.Builder
	for line := range strings.Lines(string(l.data)) {
		if privateLine.MatchString(line) {
			b.WriteString("[private line omitted]\n")
		} else {
			b.WriteString(line)
		}
	}
	return strings.TrimSpace(b.String())
}

func logSize(path string) int64 {
	if path != "" {
		if f, err := os.Lstat(path); err == nil && f.Mode().IsRegular() {
			return f.Size()
		}
	}
	return 0
}

func (l *startupLog) readNew(path string, from *int64) {
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || *from == info.Size() {
		return
	}
	if *from > info.Size() || info.Size()-*from > startupLimit {
		*from = max(0, info.Size()-startupLimit)
	}
	n, _ := io.Copy(l, io.NewSectionReader(file, *from, info.Size()-*from))
	*from += n
}

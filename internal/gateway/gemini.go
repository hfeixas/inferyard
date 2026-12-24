package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/hfeixas/inferyard/internal/translate"
)

func (g *Gateway) gemini(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1beta/models/{id...}", g.askGemini)
	mux.HandleFunc("POST /v1/models/{id...}", g.askGemini)
}

func (g *Gateway) askGemini(w http.ResponseWriter, r *http.Request) {
	in := r.Clone(r.Context())
	if keyOf(in) == "" {
		in.Header.Set("X-Api-Key", first(r.Header.Get("X-Goog-Api-Key"), r.URL.Query().Get("key")))
	}
	client, wrong := g.client(in)
	if wrong != "" {
		geminiSays(w, 401, wrong)
		return
	}
	model, stream := strings.CutSuffix(r.PathValue("id"), ":streamGenerateContent")
	if !stream {
		var ok bool
		if model, ok = strings.CutSuffix(model, ":generateContent"); !ok {
			geminiSays(w, 404, "Use generateContent or streamGenerateContent.")
			return
		}
	}
	if model == "" {
		geminiSays(w, 400, "The request names no model.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mostBody))
	if err != nil {
		geminiSays(w, 413, "The request is too large.")
		return
	}
	chat, answer, err := translate.FromGemini(body, model, stream)
	if err != nil {
		geminiSays(w, 400, err.Error())
		return
	}
	// Only the gateway needs the client's credentials, including a key in the URL.
	in.Header.Del("X-Goog-Api-Key")
	in.Header.Del("X-Api-Key")
	in.Header.Del("Authorization")
	in.URL.RawQuery = ""
	in.RequestURI = in.URL.RequestURI()
	in.Body, in.ContentLength = io.NopCloser(bytes.NewReader(chat)), int64(len(chat))
	out := &geminiWriter{ResponseWriter: w, to: answer, stream: stream}
	g.askAs("chat", func(*http.Request) (Key, string) { return client, "" })(out, in)
	out.end()
}

var geminiStatus = map[int]string{
	400: "INVALID_ARGUMENT", 401: "UNAUTHENTICATED", 403: "PERMISSION_DENIED", 404: "NOT_FOUND",
	408: "DEADLINE_EXCEEDED", 413: "RESOURCE_EXHAUSTED", 429: "RESOURCE_EXHAUSTED", 499: "CANCELLED",
	500: "INTERNAL", 501: "UNIMPLEMENTED", 502: "UNAVAILABLE", 503: "UNAVAILABLE", 504: "DEADLINE_EXCEEDED",
}

func geminiError(code int, message string) []byte {
	data, _ := json.Marshal(map[string]any{"error": map[string]any{"code": code, "status": first(geminiStatus[code], "UNKNOWN"), "message": message}})
	return data
}

func geminiSays(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	w.Write(geminiError(code, message))
}

// geminiWriter keeps the gateway's headers and flushes. Delay a non-streaming status
// until the answer can be read, so a malformed completion isn't a successful reply.
type geminiWriter struct {
	http.ResponseWriter
	to     *translate.Gemini
	stream bool // requested; a server may still answer in one piece
	sse    bool
	status int
	held   []byte
	failed bool
}

func (g *geminiWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

func (g *geminiWriter) WriteHeader(status int) {
	g.status = status
	g.Header().Del("Content-Length")
	g.sse = status == 200 && strings.HasPrefix(g.Header().Get("Content-Type"), "text/event-stream")
	if g.sse {
		g.ResponseWriter.WriteHeader(status)
	}
}

func (g *geminiWriter) Write(p []byte) (int, error) {
	if g.status == 0 {
		g.WriteHeader(200)
	}
	if !g.sse {
		g.held = append(g.held, p...)
		return len(p), nil
	}
	for rest := p; len(rest) != 0 && !g.failed; {
		line, next, whole := bytes.Cut(rest, []byte("\n"))
		if !whole {
			g.held = append(g.held, line...)
			break
		}
		if len(g.held) > 0 {
			line, g.held = append(g.held, line...), nil
		}
		if err := g.line(line); err != nil {
			return 0, err
		}
		rest = next
	}
	return len(p), nil
}

func (g *geminiWriter) line(line []byte) error {
	if bytes.HasPrefix(line, []byte(": still")) {
		_, err := io.WriteString(g.ResponseWriter, ": still working\n\n")
		return err
	}
	data, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok {
		return nil
	}
	out, err := g.to.Data(bytes.TrimSpace(data))
	if err != nil {
		g.failed = true
		out = geminiError(502, err.Error())
	}
	if len(out) > 0 {
		_, err = fmt.Fprintf(g.ResponseWriter, "data: %s\n\n", out)
	}
	return err
}

func (g *geminiWriter) end() {
	if g.sse {
		if !g.failed && len(g.held) > 0 {
			g.line(g.held)
		}
		return
	}
	if g.status == 0 { // client disconnected
		return
	}
	if g.status != 200 {
		var e struct{ Error struct{ Message string } }
		json.Unmarshal(g.held, &e)
		geminiSays(g.ResponseWriter, g.status, first(e.Error.Message, http.StatusText(g.status)))
		return
	}
	out, err := g.to.Whole(g.held)
	if err != nil {
		geminiSays(g.ResponseWriter, 502, err.Error())
		return
	}
	if g.stream {
		g.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(g.ResponseWriter, "data: %s\n\n", out)
	} else {
		g.Header().Set("Content-Type", "application/json")
		g.ResponseWriter.Write(out)
	}
}

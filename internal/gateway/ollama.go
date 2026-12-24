package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/hfeixas/inferyard/internal/translate"
)

// ollamaVersion is the version of Ollama whose API this follows. Tools ask, and turn away one that is too old.
const ollamaVersion = "0.12.6"

func (g *Gateway) ollama(mux *http.ServeMux) {
	for _, kind := range []string{"chat", "generate", "embed", "embeddings"} {
		mux.HandleFunc("POST /api/"+kind, g.askOllama(kind))
	}
	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) { reply(w, map[string]string{"version": ollamaVersion}) })
	mux.HandleFunc("GET /api/tags", g.listOllama)
	mux.HandleFunc("GET /api/ps", g.listOllama)
	mux.HandleFunc("POST /api/show", g.showOllama)
	for _, a := range []string{"POST /api/pull", "POST /api/push", "POST /api/create", "POST /api/copy", "DELETE /api/delete"} {
		mux.HandleFunc(a, func(w http.ResponseWriter, r *http.Request) {
			ollamaSays(w, 400, "This is Inferyard, a gateway. Models are started and removed on their own machines, not here.")
		})
	}
}

func ollamaSays(w http.ResponseWriter, status int, message string) {
	text, _ := json.Marshal(map[string]string{"error": message})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(text)
}

// askOllama serves a request in Ollama's API as if it had come in OpenAI's.
func (g *Gateway) askOllama(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		client, wrong := g.client(r)
		if wrong != "" {
			ollamaSays(w, 401, wrong)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mostBody))
		if err != nil {
			ollamaSays(w, 413, "The request is too large.")
			return
		}
		asked, err := translate.FromOllama(kind, body)
		if err != nil {
			ollamaSays(w, 400, err.Error())
			return
		}
		if real := g.withoutTag(asked.Model); real != asked.Model {
			var top map[string]json.RawMessage
			json.Unmarshal(asked.Body, &top)
			top["model"], _ = json.Marshal(real)
			asked.Body, _ = json.Marshal(top)
		}
		o := &ollamaWriter{ResponseWriter: w, to: translate.NewToOllama(asked)}
		if asked.Empty { // nothing to load here: say so if the model isn't there, and be done
			if m := g.listed(client, g.withoutTag(asked.Model)); m == nil {
				ollamaSays(w, 404, g.notHere(asked.Model, client.Limits))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write(o.to.Loaded())
			return
		}
		in := r.WithContext(r.Context())
		in.Body, in.ContentLength = io.NopCloser(bytes.NewReader(asked.Body)), int64(len(asked.Body))
		g.ask(asked.API)(o, in)
		o.end()
	}
}

// withoutTag takes off the ":latest" that Ollama's tools add to a name, unless something has it for its own.
func (g *Gateway) withoutTag(name string) string {
	short, had := strings.CutSuffix(name, ":latest")
	if !had {
		return name
	}
	if _, is := aliasFor(g.store.Aliases(), name); is || len(serving(g.fleet.backends(), name)) > 0 {
		return name
	}
	return short
}

// ollamaWriter takes an answer in OpenAI's API and writes it in Ollama's.
type ollamaWriter struct {
	http.ResponseWriter
	to     *translate.ToOllama
	status int
	stream bool
	held   []byte // a line, or an answer, that isn't whole yet
}

func (o *ollamaWriter) Unwrap() http.ResponseWriter { return o.ResponseWriter }

func (o *ollamaWriter) WriteHeader(status int) {
	h := o.Header()
	o.status, o.stream = status, strings.HasPrefix(h.Get("Content-Type"), "text/event-stream")
	h.Set("Content-Type", "application/json")
	h.Del("Content-Length")
	if o.stream {
		h.Set("Content-Type", "application/x-ndjson")
	}
	o.ResponseWriter.WriteHeader(status)
}

func (o *ollamaWriter) Write(p []byte) (int, error) {
	if o.status == 0 {
		o.WriteHeader(200)
	}
	o.held = append(o.held, p...)
	if !o.stream {
		return len(p), nil
	}
	for {
		line, rest, whole := bytes.Cut(o.held, []byte("\n"))
		if !whole {
			return len(p), nil
		}
		o.held = rest
		var out []byte
		if data, is := bytes.CutPrefix(line, []byte("data:")); is {
			out = o.to.Data(bytes.TrimSpace(data))
		} else if bytes.HasPrefix(line, []byte(": still")) {
			out = o.to.Alive()
		}
		if len(out) > 0 {
			if _, err := o.ResponseWriter.Write(out); err != nil {
				return 0, err
			}
		}
	}
}

// end writes an answer that came in one piece.
func (o *ollamaWriter) end() {
	if o.stream || len(o.held) == 0 {
		return
	}
	out := translate.OllamaError(o.held)
	if o.status == 200 {
		if said, err := o.to.Whole(o.held); err == nil {
			out = said
		}
	}
	o.ResponseWriter.Write(out)
}

type ollamaModel struct {
	Name     string    `json:"name"`
	Model    string    `json:"model"`
	Modified time.Time `json:"modified_at"`
	Expires  time.Time `json:"expires_at,omitzero"`
	Size     int       `json:"size"`
	VRAM     int       `json:"size_vram"`
	Digest   string    `json:"digest"`
	Details  any       `json:"details"`
	Can      []string  `json:"capabilities"`
	Context  int       `json:"context_length,omitempty"`
}

func (l listing) ollama() ollamaModel {
	sum := sha256.Sum256([]byte(l.ID))
	can := []string{"completion"}
	if l.Kind == "embedding" {
		can = []string{"embedding"}
	} else {
		if l.ToolSupport == nil || *l.ToolSupport {
			can = append(can, "tools")
		}
		if l.Vision != nil && *l.Vision {
			can = append(can, "vision")
		}
		if l.Reasoning != nil && l.Reasoning.Supported {
			can = append(can, "thinking")
		}
	}
	details := map[string]any{"parent_model": "", "format": "", "family": l.Owner, "families": []string{l.Owner}, "parameter_size": "", "quantization_level": "", "context_length": l.Context}
	return ollamaModel{Name: l.ID, Model: l.ID, Modified: time.Unix(1700000000, 0).UTC(), Digest: hex.EncodeToString(sum[:]), Details: details, Can: can, Context: l.Context}
}

// listOllama lists the names and models a key may ask for. /api/ps has those in memory now.
func (g *Gateway) listOllama(w http.ResponseWriter, r *http.Request) {
	client, wrong := g.client(r)
	if wrong != "" {
		ollamaSays(w, 401, wrong)
		return
	}
	running, out := r.URL.Path == "/api/ps", []ollamaModel{}
	for _, l := range g.list(client) {
		if (l.Kind != "chat" && l.Kind != "embedding") || (running && !l.Loaded) {
			continue
		}
		m := l.ollama()
		if running {
			m.Expires = time.Now().Add(24 * time.Hour).UTC()
		}
		out = append(out, m)
	}
	reply(w, map[string]any{"models": out})
}

func (g *Gateway) showOllama(w http.ResponseWriter, r *http.Request) {
	client, wrong := g.client(r)
	if wrong != "" {
		ollamaSays(w, 401, wrong)
		return
	}
	var ask struct{ Model, Name string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&ask) != nil {
		ollamaSays(w, 400, "The request isn't JSON.")
		return
	}
	name := g.withoutTag(first(ask.Model, ask.Name))
	l := g.listed(client, name)
	if l == nil {
		ollamaSays(w, 404, g.notHere(name, client.Limits))
		return
	}
	m := l.ollama()
	info := map[string]any{"general.architecture": "inferyard", "general.basename": l.ID}
	if l.Context > 0 {
		info["inferyard.context_length"] = l.Context
	}
	if l.Output > 0 {
		info["inferyard.max_output_tokens"] = l.Output
	}
	out := map[string]any{"modelfile": "", "parameters": "", "template": "", "license": "", "details": m.Details, "model_info": info, "capabilities": m.Can, "modified_at": m.Modified}
	if l.Reasoning != nil {
		out["thinking"] = l.ollamaThinking()
	}
	reply(w, out)
}

// byAddress lets a tool that can't send a key have it in its address: /key/KEY/api/chat. Only what a tool needs is there.
func byAddress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, is := strings.CutPrefix(r.URL.Path, "/key/")
		if !is {
			next.ServeHTTP(w, r)
			return
		}
		key, at, _ := strings.Cut(rest, "/")
		at = path.Clean("/" + at)
		if at == "/" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			io.WriteString(w, "Ollama is running") // which is what its tools look for
			return
		}
		if apiAt(at) == "" && at != "/v1/models" && !strings.HasPrefix(at, "/v1/models/") && at != "/v1/messages/count_tokens" && !slices.Contains(ollamaPaths, at) {
			http.NotFound(w, r)
			return
		}
		in := r.Clone(r.Context())
		in.URL.Path, in.URL.RawPath = at, ""
		in.Header.Del("X-Api-Key")
		in.Header.Del("Cookie")
		in.Header.Set("Authorization", "Bearer "+key)
		next.ServeHTTP(w, in)
	})
}

var ollamaPaths = []string{"/api/chat", "/api/generate", "/api/embed", "/api/embeddings", "/api/version", "/api/tags", "/api/ps", "/api/show", "/api/pull", "/api/push", "/api/create", "/api/copy", "/api/delete"}

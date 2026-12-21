package detect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// State says whether a server can be used now.
type State string

const (
	Ready   State = "ready"
	Loading State = "loading"
	// NeedsKey: it is a model server, and turned us away for want of a key.
	NeedsKey State = "needs-key"
	// Failing: it lists models but does not answer for them, such as a proxy whose engine has gone.
	Failing State = "failing"
)

// Model is one model a server offers.
type Model struct {
	ID      string `json:"id"`
	Context int    `json:"context,omitempty"`
	// Loaded is false for a model that is only on disk (Ollama, LM Studio) and would have to load first.
	Loaded bool `json:"loaded"`
	Vision bool `json:"vision,omitempty"`
	// Kind is "chat" unless the server says otherwise ("embedding").
	Kind string `json:"kind"`
}

// Load is how busy a server is, as it says itself. Slots is 0 when it doesn't say.
type Load struct {
	Slots   int `json:"slots,omitempty"`
	Running int `json:"running"`
	Waiting int `json:"waiting"`
	// Work stands for the engine's own counts of tokens: when it changes, the engine is doing something. When it doesn't,
	// that says nothing. Engines don't count a prompt until they have read it.
	Work uint32 `json:"work,omitempty"`
}

// Test is the last test request a server answered.
type Test struct {
	Model string `json:"model"`
	Ago   int    `json:"ago"` // seconds
}

// Server is an inference server found on this machine.
type Server struct {
	Port    int     `json:"port"`
	Engine  string  `json:"engine"`
	Version string  `json:"version,omitempty"`
	State   State   `json:"state"`
	Why     string  `json:"why,omitempty"`
	Models  []Model `json:"models"`
	Load    *Load   `json:"load,omitempty"`
	Tested  *Test   `json:"tested,omitempty"`
	// APIs it answers natively: "chat" (OpenAI's), "messages" (Anthropic's), "responses".
	APIs []string `json:"apis"`
	// Front is the port of the engine this server only passes requests on to, so its capacity isn't counted twice.
	Front int `json:"front,omitempty"`
	// Cloud: it offers so many models that it must be a proxy to a cloud, so it is never shared unless asked.
	Cloud bool `json:"cloud,omitempty"`

	Base string `json:"-"`
	Key  string `json:"-"`
	// own: its process is the engine itself, not something answering in its words.
	own bool
	pid int
	// mute: it listens and didn't answer in time.
	mute bool
}

// Mute says that a server known from before listens and answers nothing: some do so for as long as they work.
func (s Server) Mute() bool { return s.mute }

// cloudAt is how many models make a server a proxy to a cloud, unless its engine keeps many on disk.
const cloudAt = 25

// Options for a look around.
type Options struct {
	// Keys by port, for servers that want one. They are used on this machine and never leave it.
	Keys map[int]string
	// Skip these ports: our own.
	Skip map[int]bool
	// Known are the servers found last time. One that is too busy to say what it is stays what it was.
	Known []Server
}

var client = &http.Client{
	Timeout: 4 * time.Second,
	Transport: &http.Transport{
		Proxy: nil, DisableKeepAlives: true,
		DialContext: (&net.Dialer{Timeout: time.Second}).DialContext,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Find looks at every port this machine listens on and returns the inference servers.
func Find(ctx context.Context, o Options) ([]Server, error) {
	listeners, err := Listeners(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing the ports in use: %w", err)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var found []Server
	gate := make(chan struct{}, 32)
	for _, l := range listeners {
		if o.Skip[l.Port] {
			continue
		}
		wg.Go(func() {
			gate <- struct{}{}
			defer func() { <-gate }()
			s, ok := Look(ctx, l, o.Keys[l.Port])
			if !ok && s.mute {
				s, ok = asBefore(l, o.Known)
			}
			if ok {
				mu.Lock()
				found = append(found, s)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	sort.Slice(found, func(i, j int) bool { return found[i].Port < found[j].Port })
	markFronts(found)
	return found, nil
}

// asBefore is a server that listens and answers nothing, as it was when it last did: with no room for more.
func asBefore(l Listener, known []Server) (Server, bool) {
	for _, s := range known {
		if s.Port == l.Port && s.pid == l.PID {
			slots := 1
			if s.Load != nil {
				slots = max(1, s.Load.Slots)
			}
			s.mute, s.Load = true, &Load{Slots: slots, Running: slots}
			return s, true
		}
	}
	return Server{}, false
}

// markFronts finds the proxies: a server whose process isn't an engine, offering just what an engine here offers.
func markFronts(all []Server) {
	for i := range all {
		for j := range all {
			if !all[i].own && all[j].own && all[i].Engine == all[j].Engine && len(all[i].Models) > 0 && slices.Equal(ids(all[i]), ids(all[j])) {
				all[i].Front = all[j].Port
			}
		}
	}
}

func ids(s Server) []string {
	out := make([]string, len(s.Models))
	for i, m := range s.Models {
		out[i] = m.ID
	}
	sort.Strings(out)
	return out
}

type reply struct {
	status int
	header http.Header
	body   []byte
	late   bool // nothing came in time
}

func get(ctx context.Context, base, path, key string) (reply, bool) {
	req, err := http.NewRequestWithContext(ctx, "GET", base+path, nil)
	if err != nil {
		return reply{}, false
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("X-Api-Key", key)
	}
	res, err := client.Do(req)
	if err != nil {
		var slow net.Error
		return reply{late: errors.As(err, &slow) && slow.Timeout()}, false
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	return reply{status: res.StatusCode, header: res.Header, body: body}, true
}

func (r reply) json(v any) bool { return r.status == 200 && json.Unmarshal(r.body, v) == nil }

type listed struct {
	Data []struct {
		ID            string   `json:"id"`
		OwnedBy       string   `json:"owned_by"`
		MaxModelLen   int      `json:"max_model_len"`
		ContextLength int      `json:"context_length"`
		ContextWindow int      `json:"context_window"`
		InputTypes    []string `json:"input_types"`
		Meta          struct {
			Ctx      int `json:"n_ctx"`
			CtxTrain int `json:"n_ctx_train"`
		} `json:"meta"`
	} `json:"data"`
}

// Look asks one port what it is. ok is false when it isn't an inference server.
func Look(ctx context.Context, l Listener, key string) (Server, bool) {
	s := Server{Port: l.Port, Base: "http://" + net.JoinHostPort(l.Host, strconv.Itoa(l.Port)), Key: key, State: Ready, Models: []Model{}, APIs: []string{"chat"}}
	byProcess := engineOf(l.Exe, l.Args)
	s.own, s.pid = byProcess != "", l.PID
	r, ok := get(ctx, s.Base, "/v1/models", key)
	if !ok {
		s.mute = r.late && ctx.Err() == nil
		return s, false
	}
	if strings.HasPrefix(r.header.Get("Server"), "Inferyard") { // another gateway offers what is offered already
		return s, false
	}
	switch {
	case r.status == 401 || r.status == 403:
		// Plenty of things turn strangers away. It counts as a model server only when its process or its answer says so.
		s.Engine = first(byProcess, engineOf(r.header.Get("Server"), nil))
		if s.Engine == "" && refusedLikeAModel(r) {
			s.Engine = "openai-compatible"
		}
		if s.Engine == "" {
			return s, false
		}
		s.State, s.Why = NeedsKey, fmt.Sprintf("It wants an API key. Save the key in a file there and start the agent with --server-key %d=FILE.", l.Port)
		if key != "" {
			s.Why = fmt.Sprintf("It didn't take the key given with --server-key %d.", l.Port)
		}
		return s, true
	case r.status == 503 && byProcess != "":
		s.Engine, s.State, s.Why = byProcess, Loading, "It is still loading."
		return s, true
	}
	var list listed
	if !r.json(&list) || list.Data == nil {
		return s, false
	}
	owner := ""
	for _, m := range list.Data {
		if m.ID == "" {
			continue
		}
		owner = m.OwnedBy
		model := Model{ID: m.ID, Loaded: true, Kind: kindOf(m.ID), Context: first(m.MaxModelLen, m.ContextLength, m.ContextWindow, m.Meta.Ctx, m.Meta.CtxTrain)}
		for _, t := range m.InputTypes {
			model.Vision = model.Vision || t == "image"
		}
		s.Models = append(s.Models, model)
	}
	metrics, _ := get(ctx, s.Base, "/metrics", key)
	s.Engine = first(byProcess, engineOfMetrics(metrics), engineOfOwner(owner), engineOf(r.header.Get("Server"), nil))
	details(ctx, &s, metrics)
	if s.Engine == "" {
		s.Engine = "openai-compatible"
	}
	if s.Engine != "ollama" && s.Engine != "lmstudio" && len(s.Models) >= cloudAt {
		s.Cloud = true
	}
	return s, true
}

// signatures: a word in the process's program or first arguments, and the engine it means. The order matters: a
// wrapper's own name comes before the engine it may carry in a path.
var signatures = []struct{ word, engine string }{
	{"tensorfold", "tensorfold"}, {"inferd", "inferd"}, {"llama-server", "llama.cpp"}, {"llama_cpp.server", "llama.cpp"}, {"llamafile", "llama.cpp"}, {"koboldcpp", "koboldcpp"},
	{"vllm-mlx", "vllm-mlx"}, {"vllm", "vllm"}, {"sglang", "sglang"}, {"mlx_lm", "mlx-lm"}, {"mlx-lm", "mlx-lm"}, {"mlx_vlm", "mlx-vlm"}, {"mlx-serve", "mlx-serve"}, {"omlx", "omlx"},
	{"splash", "splash"}, {"ollama", "ollama"}, {"lm studio", "lmstudio"}, {"lm-studio", "lmstudio"}, {"lmstudio", "lmstudio"}, {"lmdeploy", "lmdeploy"}, {"tabbyapi", "tabbyapi"}, {"trtllm", "tensorrt-llm"},
	{"text-generation-launcher", "tgi"}, {"localai", "localai"}, {"local-ai", "localai"},
}

// engineOf reads the engine from a process. Only the program and what it was told to run are looked at, so a model's
// folder or a flag's value never names the engine.
// refusedLikeAModel says whether a refusal has the shape the OpenAI API gives its errors.
func refusedLikeAModel(r reply) bool {
	var body struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	return json.Unmarshal(r.body, &body) == nil && body.Error.Message != "" && body.Error.Type != ""
}

func engineOf(exe string, args []string) string {
	say := []string{filepath.Base(exe), exe}
	for i, a := range args {
		if i >= 3 || (strings.HasPrefix(a, "-") && a != "-m") {
			break
		}
		say = append(say, a)
	}
	for _, text := range say {
		text = strings.ToLower(text)
		for _, sig := range signatures {
			if strings.Contains(text, sig.word) {
				return sig.engine
			}
		}
	}
	return ""
}

func engineOfOwner(owner string) string {
	switch strings.ToLower(owner) {
	case "vllm":
		return "vllm"
	case "sglang":
		return "sglang"
	case "llamacpp":
		return "llama.cpp"
	case "tensorfold":
		return "tensorfold"
	case "inferd":
		return "inferd"
	}
	return ""
}

func engineOfMetrics(r reply) string {
	if r.status != 200 {
		return ""
	}
	for _, m := range [][2]string{{"\ntensorfold:", "tensorfold"}, {"\nvllm:", "vllm"}, {"\nsglang:", "sglang"}, {"\nllamacpp:", "llama.cpp"}} {
		if strings.Contains("\n"+string(r.body), m[0]) {
			return m[1]
		}
	}
	return ""
}

// details asks what each engine alone can say: its version, its slots, and which models are loaded.
func details(ctx context.Context, s *Server, metrics reply) {
	s.Load = loadOf(metrics)
	switch s.Engine {
	case "tensorfold":
		s.APIs = append(s.APIs, "messages")
		s.Version = version(ctx, s)
	case "vllm":
		s.APIs = append(s.APIs, "responses")
		if r, ok := get(ctx, s.Base, "/version", s.Key); ok {
			var v struct{ Version string }
			r.json(&v)
			s.Version = v.Version
		}
	case "llama.cpp":
		if r, ok := get(ctx, s.Base, "/props", s.Key); ok {
			var p struct {
				TotalSlots int    `json:"total_slots"`
				Build      string `json:"build_info"`
				Default    struct {
					Ctx int `json:"n_ctx"`
				} `json:"default_generation_settings"`
			}
			if r.json(&p) {
				s.Version = p.Build
				if p.TotalSlots > 0 {
					if s.Load == nil {
						s.Load = &Load{}
					}
					s.Load.Slots = p.TotalSlots
				}
				if p.Default.Ctx > 0 && len(s.Models) == 1 {
					s.Models[0].Context = p.Default.Ctx
				}
			}
		}
	case "ollama", "":
		ollama(ctx, s)
		if s.Engine == "" {
			lmstudio(ctx, s)
		}
	case "lmstudio":
		lmstudio(ctx, s)
	}
}

func version(ctx context.Context, s *Server) string {
	r, ok := get(ctx, s.Base, "/api/version", s.Key)
	var v struct{ Version string }
	if ok {
		r.json(&v)
	}
	return v.Version
}

// ollama: other engines answer /api/version too, so it is Ollama only when it also lists what it has at /api/tags.
func ollama(ctx context.Context, s *Server) {
	r, ok := get(ctx, s.Base, "/api/tags", s.Key)
	var tags struct {
		Models []struct{ Name string } `json:"models"`
	}
	if !ok || !r.json(&tags) || tags.Models == nil {
		return
	}
	s.Engine, s.Version = "ollama", version(ctx, s)
	loaded := map[string]int{}
	if r, ok := get(ctx, s.Base, "/api/ps", s.Key); ok {
		var ps struct {
			Models []struct {
				Name    string `json:"name"`
				Context int    `json:"context_length"`
			} `json:"models"`
		}
		r.json(&ps)
		for _, m := range ps.Models {
			loaded[m.Name] = max(m.Context, 1)
		}
	}
	for i := range s.Models {
		ctx, on := loaded[s.Models[i].ID]
		s.Models[i].Loaded = on
		if ctx > 1 {
			s.Models[i].Context = ctx
		}
	}
}

func lmstudio(ctx context.Context, s *Server) {
	r, ok := get(ctx, s.Base, "/api/v0/models", s.Key)
	var list struct {
		Data []struct {
			ID, Type, State string
			Max             int `json:"max_context_length"`
			Now             int `json:"loaded_context_length"`
		} `json:"data"`
	}
	if !ok || !r.json(&list) || list.Data == nil {
		return
	}
	s.Engine = "lmstudio"
	for _, m := range list.Data {
		for i := range s.Models {
			if s.Models[i].ID == m.ID {
				s.Models[i].Loaded, s.Models[i].Context, s.Models[i].Vision = m.State == "loaded", first(m.Now, m.Max), m.Type == "vlm"
				if m.Type == "embeddings" {
					s.Models[i].Kind = "embedding"
				}
			}
		}
	}
}

var gauge = regexp.MustCompile(`(?m)^(tensorfold:lanes|(?:tensorfold|vllm|sglang|llamacpp):(?:num_)?(?:requests?|running|queue)_?(?:running|waiting|processing|deferred|reqs)?)(?:\{[^}]*\})? ([0-9.e+]+)$`)

var work = regexp.MustCompile(`(?m)^(?:tensorfold|vllm|sglang|llamacpp):[a-z_]*(?:token|cache_usage|decode)[a-z_]*(?:\{[^}]*\})? .*$`)

// loadOf reads how busy a server is from its Prometheus metrics; nil when they don't say.
func loadOf(r reply) *Load {
	if r.status != 200 {
		return nil
	}
	l, said := &Load{}, false
	for _, m := range gauge.FindAllStringSubmatch(string(r.body), -1) {
		f, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			continue
		}
		n := int(f)
		switch m[1] {
		case "tensorfold:lanes":
			l.Slots, said = n, true
		case "tensorfold:requests_running", "vllm:num_requests_running", "sglang:num_running_reqs", "llamacpp:requests_processing":
			l.Running, said = l.Running+n, true
		case "tensorfold:requests_waiting", "vllm:num_requests_waiting", "sglang:num_queue_reqs", "llamacpp:requests_deferred":
			l.Waiting, said = l.Waiting+n, true
		}
	}
	if !said {
		return nil
	}
	h := fnv.New32a()
	for _, m := range work.FindAll(r.body, -1) {
		h.Write(m)
	}
	l.Work = h.Sum32()
	return l
}

var embeds = regexp.MustCompile(`(?i)(^|[-_/.:])(embed(ding)?s?|bge|e5|gte|minilm|rerank(er)?)([-_/.:]|$)`)

func kindOf(id string) string {
	if embeds.MatchString(id) {
		return "embedding"
	}
	return "chat"
}

func first[T comparable](values ...T) T {
	var zero T
	for _, v := range values {
		if v != zero {
			return v
		}
	}
	return zero
}

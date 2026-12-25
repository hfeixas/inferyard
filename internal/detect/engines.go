package detect

import (
	"bytes"
	"context"
	"encoding/json"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
)

// An engine is what is known of one inference engine: how to tell that a server is one, and what it alone can say.
// Each has a test built from the answers its own documentation or source shows.
type engine struct {
	id, name string
	// words in the program's name or first arguments.
	words []string
	// owners it gives as owned_by in its list of models.
	owners []string
	// metrics is how its names begin in Prometheus's format, with the ones that say how busy it is.
	metrics                 string
	running, waiting, slots string
	// apis it answers besides OpenAI's chat.
	apis []string
	// shelf: it lists models that are on disk and loads them when asked, so a long list doesn't make it a cloud.
	shelf bool
	// spent: reading its /metrics uses them up, so they are left for whoever collects them.
	spent bool
	// ask it what only it can say: its version, which models are loaded, how much they hold.
	ask func(context.Context, *Server)
	// load says how busy it is, for an engine that doesn't say so in its metrics.
	load func(context.Context, *Server) *Load
}

// engines, in the order their words are looked for: a wrapper's own name comes before the engine it may carry in a path.
var engines []engine

func init() { // set here because asking an engine looks things up in this list
	engines = []engine{
		{id: "tensorfold", name: "TensorFold", words: []string{"tensorfold"}, owners: []string{"tensorfold"}, metrics: "tensorfold:",
			running: "tensorfold:requests_running", waiting: "tensorfold:requests_waiting", slots: "tensorfold:lanes", apis: []string{"messages"}, ask: versionAt("/api/version")},
		{id: "inferd", name: "inferd", words: []string{"inferd"}, owners: []string{"inferd"}},
		{id: "llama-swap", name: "llama-swap", words: []string{"llama-swap"}, owners: []string{"llama-swap"}, shelf: true, ask: versionAt("/api/version")},
		{id: "llama.cpp", name: "llama.cpp", words: []string{"llama-server", "llama_cpp.server", "llamafile"}, owners: []string{"llamacpp"}, metrics: "llamacpp:",
			running: "llamacpp:requests_processing", waiting: "llamacpp:requests_deferred", shelf: true, ask: llamacpp, load: slotsInUse},
		{id: "koboldcpp", name: "KoboldCpp", words: []string{"koboldcpp"}, owners: []string{"koboldcpp"}, ask: koboldcpp, load: koboldLoad},
		{id: "vllm-mlx", name: "vllm-mlx", words: []string{"vllm-mlx", "vllm_mlx"}, owners: []string{"vllm-mlx", "vllm-mlx-embedding", "vllm-mlx-reranker"}, metrics: "vllm_mlx_",
			running: "vllm_mlx_scheduler_running_requests", waiting: "vllm_mlx_scheduler_waiting_requests", load: vllmMLXLoad},
		{id: "aphrodite", name: "Aphrodite", words: []string{"aphrodite"}, metrics: "sonar:", running: "sonar:num_requests_running", waiting: "sonar:num_requests_waiting", ask: versionAt("/version")},
		{id: "vllm", name: "vLLM", words: []string{"vllm"}, owners: []string{"vllm"}, metrics: "vllm:", running: "vllm:num_requests_running", waiting: "vllm:num_requests_waiting",
			apis: []string{"responses"}, ask: versionAt("/version")},
		{id: "sglang", name: "SGLang", words: []string{"sglang"}, owners: []string{"sglang"}, metrics: "sglang:", running: "sglang:num_running_reqs", waiting: "sglang:num_queue_reqs", ask: versionAt("/server_info")},
		{id: "mlx-lm", name: "MLX", words: []string{"mlx_lm", "mlx-lm"}, shelf: true, ask: mlxLM},
		{id: "mlx-vlm", name: "mlx-vlm", words: []string{"mlx_vlm", "mlx-vlm"}, shelf: true},
		{id: "mlx-serve", name: "mlx-serve", words: []string{"mlx-serve"}},
		{id: "mistralrs", name: "mistral.rs", words: []string{"mistralrs", "mistralrs-server"}},
		{id: "omlx", name: "oMLX", words: []string{"omlx"}, owners: []string{"omlx"}, shelf: true, ask: omlx, load: omlxLoad},
		{id: "splash", name: "Splash", words: []string{"splash"}},
		{id: "ollama", name: "Ollama", words: []string{"ollama"}, shelf: true, ask: ollama},
		{id: "lmstudio", name: "LM Studio", words: []string{"lm studio", "lm-studio", "lmstudio"}, shelf: true, ask: lmstudio},
		{id: "jan", name: "Jan", words: []string{"jan.app"}, shelf: true},
		{id: "lmdeploy", name: "LMDeploy", words: []string{"lmdeploy"}, owners: []string{"lmdeploy"}, metrics: "lmdeploy:", running: "lmdeploy:num_requests_running", waiting: "lmdeploy:num_requests_waiting"},
		{id: "tabbyapi", name: "TabbyAPI", words: []string{"tabbyapi"}, owners: []string{"tabbyapi"}, shelf: true, ask: tabby, load: tabbyLoad},
		{id: "tensorrt-llm", name: "TensorRT-LLM", words: []string{"trtllm"}, owners: []string{"tensorrt_llm"}, spent: true, ask: versionAt("/version")},
		{id: "tgi", name: "TGI", words: []string{"text-generation-launcher", "text-generation-router"}, metrics: "tgi_", running: "tgi_batch_current_size", waiting: "tgi_queue_size", ask: tgi},
		{id: "tei", name: "TEI", words: []string{"text-embeddings-router"}, metrics: "te_", waiting: "te_queue_size"},
		{id: "infinity", name: "Infinity", words: []string{"infinity_emb"}, owners: []string{"infinity"}, load: infinityLoad},
		{id: "localai", name: "LocalAI", words: []string{"localai", "local-ai"}, shelf: true, ask: versionAt("/version")},
		{id: "docker", name: "Docker Model Runner", words: []string{"model-runner"}, owners: []string{"docker"}, shelf: true, ask: docker, load: dockerLoad},
		{id: "lemonade", name: "Lemonade", words: []string{"lemonade"}, owners: []string{"lemonade"}, shelf: true, ask: lemonade, load: lemonadeLoad},
		{id: "exo", name: "exo", words: []string{"exo"}, owners: []string{"exo"}, shelf: true, ask: exo},
		{id: "xinference", name: "Xinference", words: []string{"xinference"}, owners: []string{"xinference"}},
		{id: "gpt4all", name: "GPT4All", words: []string{"gpt4all"}, owners: []string{"humanity"}, shelf: true},
		{id: "max", name: "MAX", words: []string{"max serve"}, ask: versionAt("/version")},
		{id: "triton", name: "Triton", words: []string{"tritonserver"}, owners: []string{"triton inference server"}},
		{id: "speaches", name: "Speaches", words: []string{"speaches"}, shelf: true},
		{id: "azure", name: "Azure AI Foundry"}, // through a proxy that signs in; told by its list of models
		{id: "kokoro", name: "Kokoro", words: []string{"kokoro"}, owners: []string{"kokoro"}},
	}
}

// Unknown is the engine of a server that speaks the API and doesn't say what it is.
const Unknown = "openai-compatible"

// EngineName is what an engine calls itself.
func EngineName(id string) string {
	if e := known(id); e != nil {
		return e.name
	}
	if p := ProviderOf(id); p != nil {
		return p.Name
	}
	return "Unknown engine"
}

func known(id string) *engine {
	for i := range engines {
		if engines[i].id == id {
			return &engines[i]
		}
	}
	return nil
}

func byOwner(owner string) string {
	owner = strings.ToLower(owner)
	for _, e := range engines {
		if owner != "" && slices.Contains(e.owners, owner) {
			return e.id
		}
	}
	return ""
}

// How busy a server is --------------------------------------------------------------------------------------------------

// metricsOf reads Prometheus's text: which engine wrote it, and how busy it says it is. load is nil when it doesn't say.
func metricsOf(r reply) (id string, load *Load) {
	if r.status != 200 {
		return "", nil
	}
	var e *engine
	l, said, h := &Load{}, false, fnv.New32a()
	for text := range bytes.Lines(r.body) {
		end := bytes.IndexAny(text, "{ ")
		if end <= 0 || text[0] == '#' {
			continue
		}
		name := string(text[:end])
		for i := range engines {
			if e == nil && engines[i].metrics != "" && strings.HasPrefix(name, engines[i].metrics) {
				e = &engines[i]
			}
		}
		if e == nil || !strings.HasPrefix(name, e.metrics) {
			continue
		}
		if strings.Contains(name, "token") || strings.Contains(name, "cache_usage") || strings.Contains(name, "decode") {
			h.Write(text)
		}
		if name != e.running && name != e.waiting && name != e.slots {
			continue
		}
		value := bytes.Fields(text[max(end, bytes.LastIndexByte(text, '}')+1):])
		if len(value) == 0 {
			continue
		}
		f, err := strconv.ParseFloat(string(value[0]), 64)
		if err != nil {
			continue
		}
		said = true
		switch name {
		case e.running:
			l.Running += int(f)
		case e.waiting:
			l.Waiting += int(f)
		case e.slots:
			l.Slots = int(f)
		}
	}
	if e == nil {
		return "", nil
	}
	if !said {
		return e.id, nil
	}
	l.Work = h.Sum32()
	return e.id, l
}

func workOf(b []byte) uint32 {
	h := fnv.New32a()
	h.Write(b)
	return h.Sum32()
}

// ask is one question to a server, its answer read into v.
func (s *Server) ask(ctx context.Context, path string, v any) bool {
	r, ok := get(ctx, s.URL(path), s.Key)
	return ok && r.json(v)
}

// slotsInUse: llama.cpp keeps its metrics off unless it is told otherwise, and its slots on.
func slotsInUse(ctx context.Context, s *Server) *Load {
	r, ok := get(ctx, s.URL("/slots"), s.Key)
	var slots []struct {
		Busy bool `json:"is_processing"`
	}
	if !ok || !r.json(&slots) || len(slots) == 0 {
		return nil
	}
	l := &Load{Slots: len(slots), Work: workOf(r.body)}
	for _, x := range slots {
		if x.Busy {
			l.Running++
		}
	}
	return l
}

func koboldLoad(ctx context.Context, s *Server) *Load {
	var p struct {
		Idle  *int `json:"idle"`
		Queue int  `json:"queue"` // the ones it is working on too
		Total int  `json:"total_gens"`
	}
	if !s.ask(ctx, "/api/extra/perf", &p) || p.Idle == nil {
		return nil
	}
	l := &Load{Work: uint32(p.Total)}
	if *p.Idle == 0 {
		l.Running, l.Waiting = 1, max(0, p.Queue-1)
	}
	return l
}

func vllmMLXLoad(ctx context.Context, s *Server) *Load {
	var p struct {
		Running *int `json:"num_running"`
		Waiting int  `json:"num_waiting"`
		Steps   int  `json:"steps_executed"`
	}
	if !s.ask(ctx, "/v1/status", &p) || p.Running == nil {
		return nil
	}
	return &Load{Running: *p.Running, Waiting: p.Waiting, Work: uint32(p.Steps)}
}

func omlxLoad(ctx context.Context, s *Server) *Load {
	var p struct {
		Active  *int `json:"active_requests"`
		Waiting int  `json:"waiting_requests"`
		Written int  `json:"total_completion_tokens"`
	}
	if !s.ask(ctx, "/api/status", &p) || p.Active == nil {
		return nil
	}
	return &Load{Running: max(0, *p.Active-p.Waiting), Waiting: p.Waiting, Work: uint32(p.Written)} // the waiting ones are active too
}

func tabbyLoad(ctx context.Context, s *Server) *Load {
	var p struct {
		Jobs      []struct{ Stage string } `json:"jobs"`
		Generated int                      `json:"generated_tokens"`
		Read      int                      `json:"prefilled_tokens"`
	}
	if !s.ask(ctx, "/v1/status", &p) || p.Jobs == nil {
		return nil
	}
	l := &Load{Work: uint32(p.Generated + p.Read)}
	if s.Load != nil {
		l.Slots = s.Load.Slots
	}
	for _, j := range p.Jobs {
		switch j.Stage {
		case "finished":
		case "queued", "waiting":
			l.Waiting++
		default:
			l.Running++
		}
	}
	return l
}

func infinityLoad(ctx context.Context, s *Server) *Load {
	var list struct {
		Data []struct {
			Stats *struct {
				Pending int `json:"results_pending"`
			} `json:"stats"`
		} `json:"data"`
	}
	if !s.ask(ctx, "/v1/models", &list) {
		return nil
	}
	l, said := &Load{}, false
	for _, m := range list.Data {
		if m.Stats != nil {
			l.Running, said = l.Running+m.Stats.Pending, true
		}
	}
	if !said {
		return nil
	}
	return l
}

type lemonadeHealth struct {
	Version string `json:"version"`
	Loaded  []struct {
		Name     string `json:"model_name"`
		Busy     bool   `json:"is_busy"`
		Context  int    `json:"max_context_window"`
		LastUse  int    `json:"last_use"`
		Parallel struct {
			Requests int `json:"requests"`
		} `json:"parallel"`
	} `json:"all_models_loaded"`
}

func (p lemonadeHealth) load() *Load {
	l := &Load{}
	for _, m := range p.Loaded {
		l.Slots += max(1, m.Parallel.Requests)
		l.Work += uint32(m.LastUse)
		if m.Busy {
			l.Running++
		}
	}
	return l
}

func lemonadeLoad(ctx context.Context, s *Server) *Load {
	var p lemonadeHealth
	if !s.ask(ctx, "/v1/health", &p) || p.Loaded == nil {
		return nil
	}
	return p.load()
}

// What each alone can say -----------------------------------------------------------------------------------------------

func versionAt(path string) func(context.Context, *Server) {
	return func(ctx context.Context, s *Server) {
		var v struct{ Version string }
		if s.ask(ctx, path, &v) {
			s.Version = v.Version
		}
	}
}

func llamacpp(ctx context.Context, s *Server) {
	var p struct {
		TotalSlots int    `json:"total_slots"`
		Build      string `json:"build_info"`
		Modalities struct {
			Vision any `json:"vision"`
		} `json:"modalities"`
		Default struct {
			Ctx int `json:"n_ctx"`
		} `json:"default_generation_settings"`
	}
	if !s.ask(ctx, "/props", &p) {
		return
	}
	s.Version = p.Build
	s.holds(p.TotalSlots)
	if len(s.Models) == 1 {
		s.Models[0].Context = positive(p.Default.Ctx, s.Models[0].Context)
		s.Models[0].setVision(p.Modalities.Vision)
	}
}

func koboldcpp(ctx context.Context, s *Server) {
	var v struct {
		Version string
		Vision  any
	}
	if s.ask(ctx, "/api/extra/version", &v) {
		s.Version = v.Version
		if len(s.Models) == 1 {
			s.Models[0].setVision(v.Vision)
		}
	}
	var most struct{ Value int }
	if len(s.Models) == 1 && s.ask(ctx, "/api/extra/true_max_context_length", &most) {
		s.Models[0].Context = positive(most.Value, s.Models[0].Context)
	}
}

// mlxLM lists every MLX model in Hugging Face's cache. Only the one it was started with is in memory.
func mlxLM(_ context.Context, s *Server) {
	with := ""
	for i, a := range s.args {
		if a == "--model" && i+1 < len(s.args) {
			with = s.args[i+1]
		} else if v, is := strings.CutPrefix(a, "--model="); is {
			with = v
		}
	}
	if len(s.Models) < 2 {
		return
	}
	for i, m := range s.Models {
		s.Models[i].Loaded = with != "" && (m.ID == with || strings.HasSuffix(m.ID, "/"+strings.Trim(with, "./")))
	}
}

func omlx(ctx context.Context, s *Server) {
	var p struct {
		Version string   `json:"version"`
		Loaded  []string `json:"loaded_models"`
	}
	if s.ask(ctx, "/api/status", &p) {
		s.Version = p.Version
		s.onlyLoaded(p.Loaded)
	}
}

func tabby(ctx context.Context, s *Server) {
	var list struct {
		Data []struct {
			ID         string `json:"id"`
			Length     int    `json:"max_model_len"`
			Parameters *struct {
				Batch  int `json:"max_batch_size"`
				Vision any `json:"use_vision"`
			} `json:"parameters"`
		} `json:"data"`
	}
	s.ask(ctx, "/v1/models", &list)
	var loaded []string
	for _, m := range list.Data {
		if m.Length == 0 { // only the loaded one has it
			continue
		}
		loaded = append(loaded, m.ID)
		if m.Parameters != nil {
			s.holds(m.Parameters.Batch)
			for i := range s.Models {
				if s.Models[i].ID == m.ID {
					s.Models[i].setVision(m.Parameters.Vision)
				}
			}
		}
	}
	s.onlyLoaded(loaded)
}

func tgi(ctx context.Context, s *Server) {
	var p struct {
		Version string
		Total   int `json:"max_total_tokens"`
	}
	if !s.ask(ctx, "/info", &p) {
		return
	}
	s.Version = p.Version
	if len(s.Models) == 1 {
		s.Models[0].Context = first(p.Total, s.Models[0].Context)
	}
}

func lemonade(ctx context.Context, s *Server) {
	var p lemonadeHealth
	if !s.ask(ctx, "/v1/health", &p) || p.Loaded == nil {
		return
	}
	s.Version = p.Version
	names := []string{}
	for _, m := range p.Loaded {
		names = append(names, m.Name)
		for i := range s.Models {
			if s.Models[i].ID == m.Name {
				s.Models[i].Context = first(m.Context, s.Models[i].Context)
			}
		}
	}
	s.onlyLoaded(names)
}

// exo lists every model it knows of. Only the ones on its disks can be offered, and only the ones placed are loaded.
func exo(ctx context.Context, s *Server) {
	var here struct {
		Data []struct{ ID string } `json:"data"`
	}
	if s.ask(ctx, "/v1/models?status=downloaded", &here) && here.Data != nil {
		s.Models = slices.DeleteFunc(s.Models, func(m Model) bool {
			return !slices.ContainsFunc(here.Data, func(x struct{ ID string }) bool { return x.ID == m.ID })
		})
	}
	var ps struct {
		Models []struct{ Name string } `json:"models"`
	}
	if s.ask(ctx, "/ollama/api/ps", &ps) {
		names := []string{}
		for _, m := range ps.Models {
			names = append(names, m.Name)
		}
		s.onlyLoaded(names)
	}
}

type dockerRunning []struct {
	Name    string `json:"model_name"`
	InUse   bool   `json:"in_use"`
	Loading bool   `json:"loading"`
}

// docker names a running model as it was asked for, so without the tag that its list has.
func docker(ctx context.Context, s *Server) {
	var ps dockerRunning
	if !s.ask(ctx, "/ps", &ps) {
		return
	}
	short := func(id string) string {
		return strings.TrimSuffix(strings.TrimPrefix(id, "docker.io/"), ":latest")
	}
	for i, m := range s.Models {
		s.Models[i].Loaded = false
		for _, x := range ps {
			s.Models[i].Loaded = s.Models[i].Loaded || (!x.Loading && short(x.Name) == short(m.ID))
		}
	}
}

func dockerLoad(ctx context.Context, s *Server) *Load {
	var ps dockerRunning
	if !s.ask(ctx, "/ps", &ps) {
		return nil
	}
	l := &Load{}
	for _, x := range ps {
		if x.InUse {
			l.Running++
		}
	}
	return l
}

// Model metadata often varies in type between versions.
func (s *Server) askDetails(ctx context.Context, path string, v any) bool {
	r, ok := get(ctx, s.URL(path), s.Key)
	return ok && r.listed(v)
}

// ollama: other engines answer /api/version too, so it is Ollama only when it also lists what it has at /api/tags.
func ollama(ctx context.Context, s *Server) {
	previous := s.shows
	s.shows = nil
	var tags struct {
		Models []struct{ Name, Digest string } `json:"models"`
	}
	if !s.askDetails(ctx, "/api/tags", &tags) || tags.Models == nil {
		return
	}
	s.Engine = "ollama"
	versionAt("/api/version")(ctx, s)
	var ps struct {
		Models []struct {
			Name    string `json:"name"`
			Context int    `json:"context_length"`
		} `json:"models"`
	}
	s.askDetails(ctx, "/api/ps", &ps)
	models := make(map[string]*Model, len(s.Models))
	for i := range s.Models {
		m := &s.Models[i]
		m.Loaded = false
		models[m.ID] = m
	}
	for _, active := range ps.Models {
		if m := models[active.Name]; m != nil {
			m.Loaded = true
			m.Context = positive(active.Context, m.Context)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, client.Timeout)
	defer cancel()
	for _, tag := range tags.Models {
		m := models[tag.Name]
		if m == nil {
			continue
		}
		info, ok := previous[tag.Digest]
		if !ok {
			info, ok = s.shows[tag.Digest]
		}
		if !ok && ctx.Err() == nil {
			info, ok = ollamaShow(ctx, s, tag.Name)
		}
		if ok {
			info.apply(m)
			if tag.Digest != "" {
				if s.shows == nil {
					s.shows = make(map[string]ollamaInfo)
				}
				s.shows[tag.Digest] = info
			}
		}
	}
}

func lmstudio(ctx context.Context, s *Server) {
	if lmstudioV1(ctx, s) {
		return
	}
	var list struct {
		Data []struct {
			details
			ID, Type, State string
			Now             int `json:"loaded_context_length"`
		} `json:"data"`
	}
	if !s.askDetails(ctx, "/api/v0/models", &list) || list.Data == nil {
		return
	}
	s.Engine = "lmstudio"
	for j := range list.Data {
		m := &list.Data[j]
		for i := range s.Models {
			if s.Models[i].ID == m.ID {
				x := &s.Models[i]
				x.Loaded, x.Context, x.Kind = m.State == "loaded", positive(m.Now, m.MaxContext, x.Context), first(kinds[m.Type], x.Kind)
				m.details.apply(x)
				if m.Type == "vlm" && !x.VisionKnown {
					x.setVision(true)
				}
			}
		}
	}
}

// LM Studio lists the on-disk key and any running instances separately.
// An instance can be addressed by a custom ID and have its own context.
func lmstudioV1(ctx context.Context, s *Server) bool {
	var list struct {
		Models []struct {
			details
			Key, Type string
			Loaded    []struct {
				ID     string
				Config struct {
					Context int `json:"context_length"`
				}
			} `json:"loaded_instances"`
		} `json:"models"`
	}
	if !s.askDetails(ctx, "/api/v1/models", &list) {
		return false
	}
	found := false
	for j := range list.Models {
		m := &list.Models[j]
		if m.Key == "" || (m.Type != "llm" && m.Type != "embedding" && m.Type != "vlm") {
			continue
		}
		for i := range s.Models {
			x := &s.Models[i]
			instance := -1
			for k, run := range m.Loaded {
				if run.ID == x.ID {
					instance = k
					break
				}
			}
			if instance < 0 {
				if m.Key != x.ID {
					continue
				}
				if len(m.Loaded) > 0 {
					instance = 0
				}
			}
			found, s.Engine = true, "lmstudio"
			x.Kind = kinds[m.Type]
			if m.Loaded != nil {
				x.Loaded = instance >= 0
			}
			if instance >= 0 {
				x.Context = positive(m.Loaded[instance].Config.Context, x.Context)
			}
			m.details.apply(x)
			if m.Type == "vlm" && !x.VisionKnown {
				x.setVision(true)
			}
		}
	}
	return found
}

// holds says how many requests the server takes at once.
func (s *Server) holds(n int) {
	if n > 0 {
		if s.Load == nil {
			s.Load = &Load{}
		}
		s.Load.Slots = n
	}
}

func (s *Server) onlyLoaded(names []string) {
	for i := range s.Models {
		s.Models[i].Loaded = slices.Contains(names, s.Models[i].ID)
	}
}

// Servers that keep their list of models somewhere else -------------------------------------------------------------------

// elsewhere tries the addresses of the engines that have no /v1/models: Docker Model Runner has it under /engines,
// Infinity at the root unless told otherwise, and TEI serves one model and describes it at /info.
func elsewhere(ctx context.Context, s *Server) (reply, bool) {
	home := s.Base
	for _, try := range []struct {
		prefix, owner string
		bare          bool
	}{{"/engines", "docker", false}, {"", "infinity", true}} {
		s.Base, s.bare = home+try.prefix, try.bare
		r, ok := get(ctx, s.URL("/v1/models"), s.Key)
		var list listed
		if ok && r.list(&list) && len(list.Data) > 0 && list.Data[0].OwnedBy == try.owner {
			return r, true
		}
	}
	s.Base, s.bare = home, false
	var info struct {
		Model   string                     `json:"model_id"`
		Served  string                     `json:"served_model_name"`
		Type    map[string]json.RawMessage `json:"model_type"`
		Length  int                        `json:"max_input_length"`
		Version string                     `json:"version"`
	}
	if !s.ask(ctx, "/info", &info) || info.Model == "" || len(info.Type) != 1 {
		return reply{}, false
	}
	m := Model{ID: first(info.Served, info.Model), Loaded: true, Context: info.Length, Kind: "other"}
	for t := range info.Type {
		m.Kind = first(kinds[t], m.Kind)
	}
	s.Engine, s.Version, s.Models, s.APIs = "tei", info.Version, []Model{m}, []string{"embeddings"}
	return reply{}, true
}

// What a model is for ---------------------------------------------------------------------------------------------------

// kinds are the words engines have for what a model does, and ours. What isn't here is told from the model's name.
var kinds = map[string]string{
	"llm": "chat", "vlm": "chat", "chat": "chat", "chat_completion": "chat", "completion_chat": "chat", "embedding": "embedding", "embeddings": "embedding", "embed": "embedding",
	"rerank": "rerank", "reranker": "rerank", "reranking": "rerank", "image": "image", "text-to-image": "image",
	"text-to-speech": "speech", "tts": "speech", "audio_tts": "speech",
	"automatic-speech-recognition": "transcription", "transcription": "transcription", "audio_stt": "transcription",
	"classifier": "other", "classification": "other", "classify": "other", "video": "other", "decision": "other", "audio_sts": "other",
}

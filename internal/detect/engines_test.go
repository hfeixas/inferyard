package detect

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The addresses, fields and shapes here are the ones each engine's own documentation or source shows, at the place "from"
// names, cut down to what matters. The values are examples.
var documented = []struct {
	engine, from string
	exe          string
	args         []string
	answers      map[string]string
	version      string
	load         *Load // Work is not compared
	models       []Model
	apis         []string
	cloud        bool
}{
	{engine: "tensorfold", from: "a TensorFold 1.4 server's own answers",
		answers: map[string]string{"/v1/models": `{"data":[{"id":"ds","owned_by":"tensorfold","max_model_len":1048576,"input_types":["text","image"]}]}`, "/api/version": `{"version":"1.4.2"}`,
			"/metrics": "tensorfold:requests_running 1\ntensorfold:num_requests_running 1\ntensorfold:requests_waiting 2\ntensorfold:lanes 1\n"},
		version: "1.4.2", load: &Load{Slots: 1, Running: 1, Waiting: 2}, models: []Model{{ID: "ds", Context: 1048576, Vision: true, VisionKnown: true, Loaded: true, Kind: "chat"}}, apis: []string{"chat", "messages"}},
	{engine: "vllm", from: "vllm/v1/metrics/loggers.py, vllm/entrypoints/openai/models/serving.py",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"Qwen/Qwen3-8B","object":"model","created":1,"owned_by":"vllm","root":"Qwen/Qwen3-8B","parent":null,"max_model_len":40960,"permission":[]}]}`,
			"/version": `{"version":"0.21.0"}`,
			"/metrics": "# HELP vllm:num_requests_running Number of requests in model execution batches.\n# TYPE vllm:num_requests_running gauge\nvllm:num_requests_running{engine=\"0\",model_name=\"Qwen/Qwen3-8B\"} 3.0\nvllm:num_requests_running{engine=\"1\",model_name=\"Qwen/Qwen3-8B\"} 2.0\nvllm:num_requests_waiting{engine=\"0\",model_name=\"Qwen/Qwen3-8B\"} 1.0\nvllm:num_requests_waiting_by_reason{engine=\"0\",reason=\"capacity\"} 1.0\n"},
		version: "0.21.0", load: &Load{Running: 5, Waiting: 1}, models: []Model{{ID: "Qwen/Qwen3-8B", Context: 40960, Loaded: true, Kind: "chat"}}, apis: []string{"chat", "responses"}},
	{engine: "sglang", from: "python/sglang/srt/entrypoints/http_server.py, docs/references/production_metrics.mdx",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"m","object":"model","created":1,"owned_by":"sglang","root":"m","parent":null,"max_model_len":131072}]}`,
			"/server_info": `{"model_path":"m","launch_command":"x","startup_time":1.5,"internal_states":[{}],"version":"0.5.6"}`,
			"/metrics":     "sglang:num_running_reqs{model_name=\"m\"} 162.0\nsglang:num_queue_reqs{model_name=\"m\"} 2826.0\nsglang:prompt_tokens_total{model_name=\"m\"} 8.128902e+06\n"},
		version: "0.5.6", load: &Load{Running: 162, Waiting: 2826}, models: []Model{{ID: "m", Context: 131072, Loaded: true, Kind: "chat"}}},
	{engine: "llama.cpp", from: "tools/server/README.md, with metrics off as they are by default",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"../models/Meta-Llama-3.1-8B-Instruct-Q4_K_M.gguf","object":"model","architecture":{"input_modalities":["text"],"output_modalities":["text"]},"created":1735142223,"owned_by":"llamacpp","meta":{"vocab_type":2,"n_vocab":128256,"n_ctx_train":131072}}]}`,
			"/slots": `[{"id":0,"id_task":135,"n_ctx":65536,"speculative":false,"is_processing":true},{"id":1,"id_task":0,"n_ctx":65536,"is_processing":false}]`,
			"/props": `{"default_generation_settings":{"n_ctx":65536},"total_slots":2,"model_path":"x.gguf","modalities":{"vision":true},"build_info":"b7000-abc","is_sleeping":false}`},
		version: "b7000-abc", load: &Load{Slots: 2, Running: 1}, models: []Model{{ID: "../models/Meta-Llama-3.1-8B-Instruct-Q4_K_M.gguf", Context: 65536, Vision: true, VisionKnown: true, Loaded: true, Kind: "chat"}}},
	{engine: "llama.cpp", from: "tools/server/README.md, GET /metrics", exe: "/opt/bin/llama-server", args: []string{"-m", "/models/vllm-style/x.gguf"},
		answers: map[string]string{"/v1/models": `{"data":[{"id":"x"}]}`, "/metrics": "llamacpp:requests_processing 1\nllamacpp:requests_deferred 3\n", "/props": `{"total_slots":4,"build_info":"b7000"}`},
		version: "b7000", load: &Load{Slots: 4, Running: 1, Waiting: 3}, models: []Model{{ID: "x", Loaded: true, Kind: "chat"}}},
	{engine: "llama.cpp", from: "tools/server/README.md, router mode: GET /models",
		answers: map[string]string{"/v1/models": `{"data":[{"id":"ggml-org/gemma-3-4b-it-GGUF:Q4_K_M","owned_by":"llamacpp","status":{"value":"loaded","args":["llama-server","-ctx","4096"]},"context_length":4096,"architecture":{"input_modalities":["text","image"],"output_modalities":["text"]}},{"id":"other","owned_by":"llamacpp","status":{"value":"unloaded"}}]}`},
		models:  []Model{{ID: "ggml-org/gemma-3-4b-it-GGUF:Q4_K_M", Context: 4096, Vision: true, VisionKnown: true, Loaded: true, Kind: "chat"}, {ID: "other", Kind: "chat"}}},
	{engine: "llama-swap", from: "internal/server/api.go, internal/server/apigroup.go",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"qwen","object":"model","created":1,"owned_by":"llama-swap","name":"Qwen","architecture":{"input_modalities":["text","image"]},"capabilities":{"vision":true},"context_length":32768,"status":{"value":"loaded"}},{"id":"llama","object":"model","created":1,"owned_by":"llama-swap","status":{"value":"unloaded"}}]}`,
			"/api/version": `{"version":"v180","commit":"abc","build_date":"2026-12-01"}`},
		version: "v180", models: []Model{{ID: "qwen", Context: 32768, Vision: true, VisionKnown: true, Loaded: true, Kind: "chat"}, {ID: "llama", Kind: "chat"}}},
	{engine: "koboldcpp", from: "koboldcpp.py; it answers Ollama's addresses too, and isn't Ollama",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"koboldcpp/gemma","object":"model","created":1,"owned_by":"koboldcpp","status":{"value":"loaded"},"permission":[],"root":"koboldcpp"}]}`,
			"/api/tags": `{"models":[{"name":"koboldcpp","model":"koboldcpp/gemma:latest"}]}`, "/api/version": `{"version":"0.7.0"}`,
			"/api/extra/version": `{"result":"KoboldCpp","version":"1.103","protected":false,"llm":true,"vision":true}`, "/api/extra/true_max_context_length": `{"value":16384}`,
			"/api/extra/perf": `{"last_process":0.1,"total_gens":7,"stop_reason":1,"queue":2,"idle":0,"uptime":55.1}`},
		version: "1.103", load: &Load{Running: 1, Waiting: 1}, models: []Model{{ID: "koboldcpp/gemma", Context: 16384, Vision: true, VisionKnown: true, Loaded: true, Kind: "chat"}}},
	{engine: "ollama", from: "docs/api.md: GET /api/tags, GET /api/ps",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"mistral:latest","object":"model","created":1,"owned_by":"library"},{"id":"nomic-embed-text:latest","object":"model","created":1,"owned_by":"library"}]}`,
			"/api/tags": `{"models":[{"name":"mistral:latest","model":"mistral:latest"},{"name":"nomic-embed-text:latest"}]}`, "/api/version": `{"version":"0.5.1"}`,
			"/api/ps": `{"models":[{"name":"mistral:latest","model":"mistral:latest","size":5137025024,"context_length":8192,"size_vram":5137025024}]}`},
		version: "0.5.1", models: []Model{{ID: "mistral:latest", Context: 8192, Loaded: true, Kind: "chat"}, {ID: "nomic-embed-text:latest", Kind: "embedding"}}},
	{engine: "lmstudio", from: "lmstudio.ai/docs/developer/rest/endpoints: GET /api/v0/models",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"qwen2-vl-7b-instruct","object":"model","owned_by":"organization_owner"},{"id":"text-embedding-nomic-embed-text-v1.5","object":"model","owned_by":"organization_owner"}]}`,
			"/api/v0/models": `{"object":"list","data":[{"id":"qwen2-vl-7b-instruct","object":"model","type":"vlm","state":"loaded","max_context_length":32768,"loaded_context_length":4096},{"id":"text-embedding-nomic-embed-text-v1.5","object":"model","type":"embeddings","state":"not-loaded","max_context_length":2048}]}`},
		models: []Model{{ID: "qwen2-vl-7b-instruct", Context: 4096, Vision: true, VisionKnown: true, Loaded: true, Kind: "chat"}, {ID: "text-embedding-nomic-embed-text-v1.5", Context: 2048, Kind: "embedding"}}},
	{engine: "mlx-lm", from: "mlx_lm/server.py: it lists every MLX model in Hugging Face's cache", exe: "/usr/bin/python3", args: []string{"-m", "mlx_lm", "server", "--model", "mlx-community/Qwen3-4B-4bit"},
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"mlx-community/Qwen3-4B-4bit","object":"model","created":1},{"id":"mlx-community/gemma-3-4b-it-4bit","object":"model","created":1}]}`},
		models:  []Model{{ID: "mlx-community/Qwen3-4B-4bit", Loaded: true, Kind: "chat"}, {ID: "mlx-community/gemma-3-4b-it-4bit", Kind: "chat"}}},
	{engine: "mlx-vlm", from: "mlx_vlm/server/app.py: _model_info", exe: "/opt/venv/bin/mlx_vlm.server",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"a","object":"model","created":1,"loaded":true,"reasoning_efforts":null},{"id":"b","object":"model","created":1,"loaded":false,"reasoning_efforts":null}]}`,
			"/metrics": `{"server":{"loaded_model":"a"}}`},
		models: []Model{{ID: "a", Loaded: true, Kind: "chat"}, {ID: "b", Kind: "chat"}}},
	{engine: "omlx", from: "omlx/server.py: GET /api/status, omlx/api/openai_models.py",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"qwen","object":"model","created":1,"owned_by":"omlx","model_type":"vlm","max_model_len":32768},{"id":"bge","object":"model","created":1,"owned_by":"omlx","model_type":"embedding","max_model_len":null},{"id":"r","object":"model","created":1,"owned_by":"omlx","model_type":"reranker","max_model_len":null}]}`,
			"/api/status": `{"status":"ok","version":"0.4.1","models_discovered":3,"models_loaded":1,"loaded_models":["qwen"],"total_requests":9,"active_requests":3,"waiting_requests":1,"total_completion_tokens":100}`},
		version: "0.4.1", load: &Load{Running: 2, Waiting: 1}, models: []Model{{ID: "qwen", Context: 32768, Vision: true, VisionKnown: true, Loaded: true, Kind: "chat"}, {ID: "bge", Kind: "embedding"}, {ID: "r", Kind: "rerank"}}},
	{engine: "vllm-mlx", from: "vllm_mlx/server.py: GET /v1/status, GET /v1/models",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"m","object":"model","created":1,"owned_by":"vllm-mlx"},{"id":"bge-m3","object":"model","created":1,"owned_by":"vllm-mlx-embedding"}]}`,
			"/v1/status": `{"status":"running","model":"m","uptime_s":12.5,"steps_executed":40,"num_running":2,"num_waiting":1,"requests":[]}`},
		load: &Load{Running: 2, Waiting: 1}, models: []Model{{ID: "m", Loaded: true, Kind: "chat"}, {ID: "bge-m3", Loaded: true, Kind: "embedding"}}},
	{engine: "lmdeploy", from: "lmdeploy/serve/openai/protocol.py, lmdeploy/metrics/loggers.py",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"internlm","object":"model","created":1,"owned_by":"lmdeploy","root":"internlm","parent":null,"permission":[]}]}`,
			"/metrics": "lmdeploy:num_requests_running{model_name=\"internlm\"} 4.0\nlmdeploy:num_requests_waiting{model_name=\"internlm\"} 2.0\nlmdeploy:num_api_requests_waiting{model_name=\"internlm\"} 9.0\n"},
		load: &Load{Running: 4, Waiting: 2}, models: []Model{{ID: "internlm", Loaded: true, Kind: "chat"}}},
	{engine: "tabbyapi", from: "endpoints/core/types/model.py, endpoints/core/types/status.py",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"Qwen-exl3","object":"model","created":1,"owned_by":"tabbyAPI","parameters":{"max_seq_len":32768,"max_batch_size":4,"use_vision":true},"meta":{"n_ctx_train":131072,"n_ctx":32768},"max_model_len":32768},{"id":"Other-exl3","object":"model","created":1,"owned_by":"tabbyAPI","parameters":null,"meta":null,"max_model_len":null}]}`,
			"/v1/status": `{"jobs":[{"request_id":"a","stage":"generating"},{"request_id":"b","stage":"prefill"},{"request_id":"c","stage":"queued"}],"recent":[{"request_id":"z","stage":"finished"}],"generated_tokens":500,"prefilled_tokens":900}`},
		load: &Load{Slots: 4, Running: 2, Waiting: 1}, models: []Model{{ID: "Qwen-exl3", Context: 32768, Vision: true, VisionKnown: true, Loaded: true, Kind: "chat"}, {ID: "Other-exl3", Kind: "chat"}}},
	{engine: "tensorrt-llm", from: "tensorrt_llm/serve/openai_server.py: GET /version; its /metrics must not be read",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"m","object":"model","created":1,"owned_by":"tensorrt_llm"}]}`, "/version": `{"version":"1.3.0"}`, "/metrics": "never"},
		version: "1.3.0", models: []Model{{ID: "m", Loaded: true, Kind: "chat"}}},
	{engine: "tgi", from: "router/src/lib.rs: Info, router/src/server.rs, backends/v3/src/queue.rs",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"bigscience/bloom-560m","object":"model","created":0,"owned_by":"bigscience/bloom-560m"}]}`,
			"/info":    `{"model_id":"bigscience/bloom-560m","model_sha":"e985","model_pipeline_tag":"text-generation","max_concurrent_requests":128,"max_input_tokens":1024,"max_total_tokens":2048,"router":"text-generation-router","version":"3.3.6"}`,
			"/metrics": "tgi_batch_current_size 6\ntgi_batch_current_max_tokens 4096\ntgi_queue_size 2\n"},
		version: "3.3.6", load: &Load{Running: 6, Waiting: 2}, models: []Model{{ID: "bigscience/bloom-560m", Context: 2048, Loaded: true, Kind: "chat"}}},
	{engine: "tei", from: "router/src/lib.rs: Info, core/src/queue.rs; it has no list of models",
		answers: map[string]string{"/info": `{"model_id":"thenlper/gte-base","model_sha":"fca1","model_dtype":"float16","served_model_name":"thenlper/gte-base","model_type":{"embedding":{"pooling":"cls"}},"max_concurrent_requests":512,"max_input_length":512,"max_batch_tokens":16384,"max_client_batch_size":32,"version":"1.10.0"}`,
			"/metrics": "te_request_count{method=\"single\"} 4\nte_queue_size 3\n"},
		version: "1.10.0", load: &Load{Waiting: 3}, models: []Model{{ID: "thenlper/gte-base", Context: 512, Loaded: true, Kind: "embedding"}}, apis: []string{"embeddings"}},
	{engine: "tei", from: "router/src/lib.rs: ModelType::Reranker",
		answers: map[string]string{"/info": `{"model_id":"BAAI/bge-reranker-large","served_model_name":"rank","model_type":{"reranker":{"id2label":{"0":"LABEL_0"},"label2id":{"LABEL_0":0}}},"max_input_length":512,"version":"1.10.0"}`},
		version: "1.10.0", models: []Model{{ID: "rank", Context: 512, Loaded: true, Kind: "rerank"}}, apis: []string{"embeddings"}},
	{engine: "infinity", from: "infinity_emb/infinity_server.py: GET /models, at the root unless told otherwise",
		answers: map[string]string{"/models": `{"data":[{"id":"michaelfeil/bge-small-en-v1.5","stats":{"queue_fraction":0.0,"queue_absolute":0,"results_pending":2,"batch_size":32},"object":"model","owned_by":"infinity","created":1,"backend":"torch","capabilities":["embed"]}],"object":"list"}`},
		load:    &Load{Running: 2}, models: []Model{{ID: "michaelfeil/bge-small-en-v1.5", Loaded: true, Kind: "embedding"}}},
	{engine: "localai", from: "core/http/endpoints/openai/list.go, core/http/routes/localai.go: GET /version", exe: "/usr/bin/local-ai", args: []string{"run"},
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"gemma","object":"model"}]}`, "/version": `{"version":"v3.8.0 (abc)"}`},
		version: "v3.8.0 (abc)", models: []Model{{ID: "gemma", Loaded: true, Kind: "chat"}}},
	{engine: "docker", from: "pkg/inference/models/api.go, pkg/inference/scheduling/api.go; everything is under /engines",
		answers: map[string]string{"/engines/v1/models": `{"object":"list","data":[{"id":"docker.io/ai/smollm2:latest","object":"model","created":1,"owned_by":"docker"},{"id":"docker.io/ai/gemma3:latest","object":"model","created":1,"owned_by":"docker"}]}`,
			"/engines/ps": `[{"backend_name":"llama.cpp","model_name":"ai/smollm2","mode":"completion","in_use":true}]`},
		load: &Load{Running: 1}, models: []Model{{ID: "docker.io/ai/smollm2:latest", Loaded: true, Kind: "chat"}, {ID: "docker.io/ai/gemma3:latest", Kind: "chat"}}},
	{engine: "lemonade", from: "docs/api/openai.md: GET /v1/models, docs/api/lemonade.md: GET /v1/health",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"Qwen3-0.6B-GGUF","created":1234567890,"object":"model","owned_by":"lemonade","recipe":"llamacpp","size":0.356,"max_context_window":40960,"context_length":40960,"downloaded":true,"labels":["chat","reasoning","tool-calling"]},{"id":"Phishing-Email-Detection-ONNX","created":1234567890,"object":"model","owned_by":"lemonade","recipe":"onnxruntime","labels":["classification"]}]}`,
			"/v1/health": `{"status":"ok","version":"2026.52.0","model_loaded":"Qwen3-0.6B-GGUF","all_models_loaded":[{"model_name":"Qwen3-0.6B-GGUF","last_use":501728587,"type":"llm","is_busy":true,"max_context_window":40960,"parallel":{"requests":2,"context_tokens":40960}}]}`},
		version: "2026.52.0", load: &Load{Slots: 2, Running: 1}, models: []Model{{ID: "Qwen3-0.6B-GGUF", Context: 40960, Loaded: true, Kind: "chat", ToolSupport: new(true), Reasoning: &Reasoning{Supported: true}}, {ID: "Phishing-Email-Detection-ONNX", Kind: "other"}}},
	{engine: "exo", from: "src/exo/api/main.py: get_models, ollama_ps; it lists its whole catalogue",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[` + strings.Repeat(`{"id":"mlx-community/far","object":"model","owned_by":"exo"},`, 40) + `{"id":"mlx-community/here","object":"model","owned_by":"exo","context_length":131072},{"id":"mlx-community/placed","object":"model","owned_by":"exo","context_length":8192}]}`,
			"/v1/models?status=downloaded": `{"object":"list","data":[{"id":"mlx-community/here"},{"id":"mlx-community/placed"}]}`, "/ollama/api/ps": `{"models":[{"name":"mlx-community/placed","model":"mlx-community/placed","size":0}]}`},
		models: []Model{{ID: "mlx-community/here", Context: 131072, Kind: "chat"}, {ID: "mlx-community/placed", Context: 8192, Loaded: true, Kind: "chat"}}},
	{engine: "xinference", from: "xinference/api/restful_api.py: list_models",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"qwen","object":"model","created":0,"owned_by":"xinference","model_type":"LLM","model_name":"qwen3","context_length":40960},{"id":"ranker","object":"model","created":0,"owned_by":"xinference","model_type":"rerank","model_name":"x"}]}`},
		models:  []Model{{ID: "qwen", Context: 40960, Loaded: true, Kind: "chat"}, {ID: "ranker", Loaded: true, Kind: "rerank"}}},
	{engine: "gpt4all", from: "gpt4all-chat/src/server.cpp: modelToJson",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"Llama 3 8B Instruct","object":"model","created":0,"owned_by":"humanity","root":"Llama 3 8B Instruct","parent":null,"permission":[]}]}`},
		models:  []Model{{ID: "Llama 3 8B Instruct", Loaded: true, Kind: "chat"}}},
	{engine: "max", from: "max/python/max/serve/api_server.py: GET /version, router/openai_routes.py", exe: "/usr/bin/python3", args: []string{"/opt/venv/bin/max", "serve", "--model", "google/gemma-3-4b-it"},
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"google/gemma-3-4b-it","object":"model","created":1,"owned_by":"","max_model_len":8192}]}`, "/version": `{"version":"26.6.0"}`},
		version: "26.6.0", models: []Model{{ID: "google/gemma-3-4b-it", Context: 8192, Loaded: true, Kind: "chat"}}},
	{engine: "triton", from: "python/openai/openai_frontend/engine/triton_engine.py",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"llama","created":1,"object":"model","owned_by":"Triton Inference Server"}]}`},
		models:  []Model{{ID: "llama", Loaded: true, Kind: "chat"}}},
	{engine: "aphrodite", from: "sonar/v1/metrics/loggers.py",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"m","object":"model","owned_by":"vllm","max_model_len":4096}]}`, "/metrics": "sonar:num_requests_running{engine=\"0\"} 1.0\nsonar:num_requests_waiting{engine=\"0\"} 0.0\n", "/version": `{"version":"0.12.0"}`},
		version: "0.12.0", load: &Load{Running: 1}, models: []Model{{ID: "m", Context: 4096, Loaded: true, Kind: "chat"}}},
	{engine: "speaches", from: "src/speaches/api_types.py: Model", exe: "/opt/speaches/.venv/bin/uvicorn", args: []string{"speaches.main:create_app"},
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"Systran/faster-distil-small.en","created":1,"object":"model","owned_by":"Systran","language":["en"],"task":"automatic-speech-recognition"},{"id":"speaches-ai/Kokoro-82M","created":1,"object":"model","owned_by":"speaches-ai","language":["multilingual"],"task":"text-to-speech"}]}`},
		models:  []Model{{ID: "Systran/faster-distil-small.en", Loaded: true, Kind: "transcription"}, {ID: "speaches-ai/Kokoro-82M", Loaded: true, Kind: "speech"}}},
	{engine: "kokoro", from: "api/src/routers/openai_compatible.py: list_models",
		answers: map[string]string{"/v1/models": `{"object":"list","data":[{"id":"tts-1","object":"model","created":1686935002,"owned_by":"kokoro"},{"id":"kokoro","object":"model","created":1686935002,"owned_by":"kokoro"}]}`},
		models:  []Model{{ID: "tts-1", Loaded: true, Kind: "speech"}, {ID: "kokoro", Loaded: true, Kind: "speech"}}},
	{engine: Unknown, from: "a proxy of one's own, with a cloud's models", exe: "/usr/bin/python3", args: []string{"proxy.py", "--upstream", "vllm"}, cloud: true,
		answers: map[string]string{"/v1/models": `{"data":[` + strings.TrimSuffix(fmt.Sprintf(strings.Repeat(`{"id":"m%d"},`, 40), numbers(40)...), ",") + `]}`}},
	{engine: "azure", from: "Azure AI Foundry's own answer, through a proxy that signs in", cloud: true,
		answers: map[string]string{"/v1/models": `{"object":"list","data":[
			{"status":"succeeded","capabilities":{"fine_tune":true,"inference":true,"completion":false,"chat_completion":true,"embeddings":false},"lifecycle_status":"generally-available","deprecation":{"inference":1763078400},"id":"gpt-5.5","created_at":1700006400,"object":"model"},
			{"status":"succeeded","capabilities":{"inference":true,"chat_completion":false,"embeddings":true},"lifecycle_status":"generally-available","created_at":1671408000,"id":"ada-002","object":"model"},
			{"status":"succeeded","capabilities":{"inference":true,"chat_completion":false,"embeddings":false},"lifecycle_status":"generally-available","id":"gpt-5-codex","object":"model"},
			{"status":"succeeded","capabilities":{"inference":true,"chat_completion":false,"embeddings":false},"lifecycle_status":"generally-available","id":"gpt-image-2","object":"model"},
			{"status":"succeeded","capabilities":{"inference":true,"chat_completion":true,"embeddings":false},"lifecycle_status":"legacy","id":"gpt-5.5","object":"model"}]}`},
		models: []Model{{ID: "gpt-5.5", Loaded: true, Kind: "chat", Made: 1700006400, Ends: 1763078400}, {ID: "ada-002", Loaded: true, Kind: "embedding", Made: 1671408000}, {ID: "gpt-5-codex", Loaded: true, Kind: "other"}, {ID: "gpt-image-2", Loaded: true, Kind: "image"}}},
	{engine: Unknown, from: "one with a field that isn't what others have there",
		answers: map[string]string{"/v1/models": `{"data":[{"id":"m","context_length":"8192","capabilities":{"vision":true},"status":"up","max_model_len":4096}]}`},
		models:  []Model{{ID: "m", Context: 4096, Loaded: true, Vision: true, VisionKnown: true, Kind: "chat"}}},
}

// Days are only worth something where they tell a cloud's models apart.
func TestWhenModelsCameOutAndWhenTheyStop(t *testing.T) {
	list := func(n int, made func(i int) string) string {
		all := make([]string, n)
		for i := range all {
			all[i] = fmt.Sprintf(`{"id":"m%d"%s}`, i, made(i))
		}
		return `{"data":[` + strings.Join(all, ",") + `]}`
	}
	now := time.Now().Unix()
	for _, c := range []struct {
		name, list string
		made, ends int64 // of the second
	}{
		{"a cloud that says both, one as a number and one as a date", list(40, func(i int) string {
			return fmt.Sprintf(`,"created":%d,"expiration_date":"2027-01-28"`, 1700000000+i*100000)
		}), 1700100000, 1801094400},
		{"a cloud whose days are odd", list(40, func(i int) string {
			return fmt.Sprintf(`,"created":%d,"created_at":"soon","expiration_date":null,"deprecation":"no"`, 1700000000+i*100000)
		}), 1700100000, 0},
		{"a proxy that gives one day for all", list(40, func(int) string { return `,"created":1677610602` }), 0, 0},
		{"a proxy that says now", list(40, func(i int) string { return fmt.Sprintf(`,"created":%d`, now+int64(i)) }), 0, 0},
		{"a server of one's own", list(2, func(i int) string { return fmt.Sprintf(`,"created":%d`, 1700000000+i*100000) }), 0, 0},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/models" {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte(c.list))
		}))
		u, _ := url.Parse(srv.URL)
		port, _ := strconv.Atoi(u.Port())
		s, ok := Look(t.Context(), Listener{Port: port, Host: u.Hostname()}, "")
		srv.Close()
		if !ok || len(s.Models) < 2 || s.Models[1].Made != c.made || s.Models[1].Ends != c.ends {
			t.Errorf("%s: %v, %+v", c.name, ok, s.Models[:min(2, len(s.Models))])
		}
	}
}

func numbers(n int) (all []any) {
	for i := range n {
		all = append(all, i)
	}
	return all
}

func TestEachEngineByItsOwnAnswers(t *testing.T) {
	for _, c := range documented {
		t.Run(c.engine+" from "+strings.ReplaceAll(c.from, "/", "."), func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if c.engine == "tensorrt-llm" && r.URL.Path == "/metrics" {
					t.Error("reading its metrics takes them from whoever collects them")
				}
				body, ok := c.answers[r.URL.RequestURI()]
				if !ok {
					http.NotFound(w, r)
					return
				}
				w.Write([]byte(body))
			}))
			t.Cleanup(srv.Close)
			u, _ := url.Parse(srv.URL)
			port, _ := strconv.Atoi(u.Port())
			s, ok := Look(t.Context(), Listener{Port: port, Host: u.Hostname(), Exe: c.exe, Args: c.args}, "")
			if !ok || s.Engine != c.engine || s.Version != c.version || s.Cloud != c.cloud {
				t.Fatalf("got %q %q, cloud %v (%v)", s.Engine, s.Version, s.Cloud, ok)
			}
			if c.models != nil && !reflect.DeepEqual(s.Models, c.models) {
				t.Errorf("models\n got %+v\nwant %+v", s.Models, c.models)
			}
			if c.apis != nil && !slices.Equal(s.APIs, c.apis) {
				t.Errorf("answers %v, want %v", s.APIs, c.apis)
			}
			for _, when := range []string{"at first", "when asked again"} {
				if (s.Load == nil) != (c.load == nil) || (s.Load != nil && (s.Load.Slots != c.load.Slots || s.Load.Running != c.load.Running || s.Load.Waiting != c.load.Waiting)) {
					t.Errorf("load %s: got %+v, want %+v", when, s.Load, c.load)
				}
				if !Refresh(t.Context(), &s) {
					t.Error("it answers, and was taken for gone")
				}
			}
		})
	}
}

// Every engine is tested or says why not, and the README lists them all.
func TestNoEngineIsLeftOut(t *testing.T) {
	byProcessOnly := []string{"inferd", "mlx-serve", "mistralrs", "splash", "jan"} // nothing in their answers tells them apart
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range engines {
		tested := slices.Contains(byProcessOnly, e.id)
		for _, c := range documented {
			tested = tested || c.engine == e.id
		}
		if !tested {
			t.Errorf("%s has no test from its own answers", e.name)
		}
		if !strings.Contains(string(readme), "| "+e.name+" |") {
			t.Errorf("%s isn't in the README's table", e.name)
		}
		for _, w := range e.words {
			if got := engineOf("/usr/bin/python3", strings.Fields("-m "+w)); got != e.id && !strings.Contains(w, " ") {
				t.Errorf("%q means %s, not %s", w, got, e.id)
			}
		}
	}
	if n := strconv.Itoa(len(engines)) + " engines"; !strings.Contains(string(readme), "All "+n) || !strings.Contains(string(readme), "["+n+"]") {
		t.Errorf("the README should say %s, twice", n)
	}
	for path, want := range map[string]string{"/Users/exodus/bin/server": "", "/opt/exo/.venv/bin/exo": "exo", "/Applications/LM Studio.app/Contents/MacOS/LM Studio": "lmstudio", "/opt/koboldcpp-linux-x64": "koboldcpp", "/Applications/Jan.app/Contents/MacOS/Jan": "jan", "/usr/bin/vllm-mlx": "vllm-mlx"} {
		if got := engineOf(path, nil); got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}

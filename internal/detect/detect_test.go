package detect

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func fake(t *testing.T, answers map[string]string, status int) Listener {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		body, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	return Listener{Port: port, Host: u.Hostname()}
}

func TestLookNamesEachEngine(t *testing.T) {
	one := `{"object":"list","data":[{"id":"m","owned_by":"x"}]}`
	for name, c := range map[string]struct {
		exe     string
		args    []string
		answers map[string]string
		engine  string
		check   func(*testing.T, Server)
	}{
		"tensorfold answers /api/version as ollama does": {
			answers: map[string]string{"/v1/models": `{"data":[{"id":"ds","owned_by":"tensorfold","max_model_len":1048576,"input_types":["text","image"]}]}`, "/api/version": `{"version":"1.4.2"}`,
				"/metrics": "tensorfold:requests_running 1\ntensorfold:num_requests_running 1\ntensorfold:requests_waiting 2\ntensorfold:lanes 1\n"},
			engine: "tensorfold", check: func(t *testing.T, s Server) {
				if s.Version != "1.4.2" || s.Models[0].Context != 1048576 || !s.Models[0].Vision || s.Load.Slots != 1 || s.Load.Running != 1 || s.Load.Waiting != 2 {
					t.Errorf("got %+v load %+v", s, s.Load)
				}
			}},
		"vllm by its metrics": {
			answers: map[string]string{"/v1/models": one, "/version": `{"version":"0.21.0"}`, "/metrics": "vllm:num_requests_running{engine=\"0\",model_name=\"m\"} 3.0\nvllm:num_requests_waiting{engine=\"0\"} 1.0\n"},
			engine:  "vllm", check: func(t *testing.T, s Server) {
				if s.Load.Running != 3 || s.Load.Waiting != 1 || s.Version != "0.21.0" {
					t.Errorf("got %+v load %+v", s, s.Load)
				}
			}},
		"llama.cpp and its slots": {
			exe: "/opt/bin/llama-server", args: []string{"-m", "/models/vllm-style/x.gguf"},
			answers: map[string]string{"/v1/models": one, "/props": `{"total_slots":4,"build_info":"b7000","default_generation_settings":{"n_ctx":32768}}`},
			engine:  "llama.cpp", check: func(t *testing.T, s Server) {
				if s.Load.Slots != 4 || s.Models[0].Context != 32768 {
					t.Errorf("got %+v load %+v", s, s.Load)
				}
			}},
		"ollama, with only one model in memory": {
			answers: map[string]string{"/v1/models": `{"data":[{"id":"a:7b"},{"id":"nomic-embed-text:latest"}]}`, "/api/tags": `{"models":[{"name":"a:7b"}]}`, "/api/version": `{"version":"0.40.9"}`, "/api/ps": `{"models":[{"name":"a:7b","context_length":8192}]}`},
			engine:  "ollama", check: func(t *testing.T, s Server) {
				if !s.Models[0].Loaded || s.Models[1].Loaded || s.Models[1].Kind != "embedding" || s.Models[0].Context != 8192 {
					t.Errorf("got %+v", s.Models)
				}
			}},
		"mlx through python -m":              {exe: "/usr/bin/python3", args: []string{"-m", "mlx_lm", "server", "--model", "ollama/x"}, answers: map[string]string{"/v1/models": one}, engine: "mlx-lm"},
		"something else that speaks the API": {exe: "/usr/bin/python3", args: []string{"proxy.py", "--upstream", "vllm"}, answers: map[string]string{"/v1/models": one}, engine: "openai-compatible"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := fake(t, c.answers, 0)
			l.Exe, l.Args = c.exe, c.args
			s, ok := Look(context.Background(), l, "")
			if !ok || s.Engine != c.engine {
				t.Fatalf("got %q (%v), want %q", s.Engine, ok, c.engine)
			}
			if c.check != nil {
				c.check(t, s)
			}
		})
	}
}

func TestLookLeavesOthersAlone(t *testing.T) {
	stranger := fake(t, nil, 401)
	if _, ok := Look(context.Background(), stranger, ""); ok {
		t.Error("something that wants a password isn't a model server because of that")
	}
	stranger.Exe = "/usr/local/bin/tensorfold"
	if s, ok := Look(context.Background(), stranger, ""); !ok || s.State != NeedsKey {
		t.Errorf("a known engine that wants a key: got %v %v", ok, s.State)
	}
	if _, ok := Look(context.Background(), fake(t, map[string]string{"/v1/models": "<html>"}, 0), ""); ok {
		t.Error("a web page isn't a model list")
	}
}

func TestParsers(t *testing.T) {
	got := onePerPort(parseLsof([]byte("p10\nn*:8000\np11\nn[::1]:9000\nn127.0.0.1:9000\np12\nn10.0.0.5:8888\np13\nn*:22\n")))
	if len(got) != 3 || got[0].Host != "127.0.0.1" || got[0].Bind != "*" || got[1].Host != "10.0.0.5" || got[2].Host != "127.0.0.1" || got[2].PID != 11 {
		t.Errorf("lsof: %+v", got)
	}
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "net"), 0o755)
	table := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 0500000A:22B8 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 555 1\n" +
		"   1: 0100007F:1F40 00000000:0000 01 00000000:00000000 00:00000000 00000000  1000        0 556 1\n"
	os.WriteFile(filepath.Join(root, "net", "tcp"), []byte(table), 0o644)
	os.MkdirAll(filepath.Join(root, "77", "fd"), 0o755)
	os.Symlink("socket:[555]", filepath.Join(root, "77", "fd", "3"))
	os.WriteFile(filepath.Join(root, "77", "cmdline"), []byte("/opt/tensorfold\x00serve\x00"), 0o644)
	linux := linuxListeners(root)
	if len(linux) != 1 || linux[0].Host != "10.0.0.5" || linux[0].Port != 8888 || linux[0].PID != 77 || linux[0].Exe != "/opt/tensorfold" {
		t.Errorf("proc: %+v", linux)
	}
}

func TestAContainersServerIsKnownByItsCommandLine(t *testing.T) {
	proc := t.TempDir()
	write := func(path, text string) {
		full := filepath.Join(proc, path)
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 10.0.0.5:8888 and 127.0.0.1:5555, both listening, their processes' sockets not ours to see.
	write("net/tcp", "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"+
		"   0: 0500000A:22B8 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 77 1 0 100 0 0 10 0\n"+
		"   1: 0100007F:15B3 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 78 1 0 100 0 0 10 0\n")
	write("40/cmdline", "tensorfold\x00serve\x00/model\x00--host\x0010.0.0.5\x00--port\x008888\x00")
	write("41/cmdline", "vim\x00notes-5555\x00")
	got := onePerPort(linuxListeners(proc))
	if len(got) != 2 || got[0].Port != 5555 || got[0].PID != 0 || got[1].Port != 8888 || got[1].PID != 40 || got[1].Host != "10.0.0.5" {
		t.Fatalf("%+v", got)
	}
}

func TestWhoRefusesMatters(t *testing.T) {
	for name, c := range map[string]struct {
		server, body, engine string
		found                bool
	}{
		"an engine that names itself": {"TensorFold", `{"error": {"message": "A valid API key is required", "type": "invalid_request_error"}}`, "tensorfold", true},
		"OpenAI's error":              {"", `{"error":{"message":"Unauthorized","type":"invalid_request_error"}}`, "openai-compatible", true},
		"some other service":          {"", `{"error":"Not the hub."}`, "", false},
		"nothing said":                {"AirTunes/950.7.1", ``, "", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Server", c.server)
			w.WriteHeader(401)
			io.WriteString(w, c.body)
		}))
		u, _ := url.Parse(srv.URL)
		port, _ := strconv.Atoi(u.Port())
		s, ok := Look(t.Context(), Listener{Port: port, Host: "127.0.0.1"}, "")
		if ok != c.found || (ok && (s.Engine != c.engine || s.State != NeedsKey)) {
			t.Errorf("%s: %v %+v", name, ok, s)
		}
		srv.Close()
	}
}

func TestWorkMovesWithTokensAndNothingElse(t *testing.T) {
	read := func(tokens, bytes string) uint32 {
		return loadOf(reply{status: 200, body: []byte("vllm:num_requests_running 1\nvllm:generation_tokens_total{engine=\"0\"} " + tokens + "\nvllm:process_footprint_bytes " + bytes + "\n")}).Work
	}
	if read("10", "1") != read("10", "2") {
		t.Error("memory counted as work")
	}
	if read("10", "1") == read("11", "1") {
		t.Error("a new token didn't count")
	}
}

// Some servers answer nothing at all while they work. That must not make them disappear.
func TestAServerTooBusyToSayWhatItIsStaysWhatItWas(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-hold }))
	defer srv.Close()
	defer close(hold)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	l := Listener{Port: n, Host: "127.0.0.1", PID: 7}
	s, ok := Look(t.Context(), l, "")
	if ok || !s.Mute() {
		t.Fatalf("%v %+v", ok, s)
	}
	was := Server{Port: n, Engine: "mlx-lm", State: Ready, Models: []Model{{ID: "m"}}, pid: 7}
	if s, ok := asBefore(l, []Server{was}); !ok || s.Engine != "mlx-lm" || !s.Mute() || s.Load.Running != s.Load.Slots {
		t.Errorf("%v %+v", ok, s)
	}
	l.PID = 8 // something else has the port now
	if s, ok := asBefore(l, []Server{was}); ok {
		t.Errorf("another program passed for it: %+v", s)
	}
}

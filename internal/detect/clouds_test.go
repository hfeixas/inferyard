package detect

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestWhereACloudIs(t *testing.T) {
	for _, c := range []struct{ provider, typed, want string }{
		{"openai", "", "https://api.openai.com/v1"},
		{"other", "https://llm.example.com", "https://llm.example.com/v1"},
		{"other", " https://llm.example.com/v1/ ", "https://llm.example.com/v1"},
		{"other", "https://llm.example.com/api/openai/v1/chat/completions", "https://llm.example.com/api/openai/v1"},
		{"other", "https://llm.example.com/v1/models", "https://llm.example.com/v1"},
		{"azure", "https://mine.openai.azure.com", "https://mine.openai.azure.com/openai/v1"},
		{"azure", "https://mine.openai.azure.com/openai/deployments/x/chat/completions?api-version=2024-10-21", "https://mine.openai.azure.com/openai/v1"},
		{"other", "http://127.0.0.1:9000/v1", "http://127.0.0.1:9000/v1"},
		{"other", "http://box.local:9000", "http://box.local:9000/v1"},
		{"other", "http://100.64.0.7:9000", "http://100.64.0.7:9000/v1"},
		{"other", "", "Say where"},
		{"other", "llm.example.com", "That isn't an address"},
		{"other", "ftp://llm.example.com", "That isn't an address"},
		{"other", "http://llm.example.com/v1", "has to begin with https://"},
		{"other", "http://8.8.8.8/v1", "has to begin with https://"},
		{"other", "http://169.254.169.254/v1", "has to begin with https://"},
		{"other", "https://me:secret@llm.example.com/v1", "Leave out everything"},
		{"other", "https://llm.example.com/v1?key=secret", "Leave out everything"},
	} {
		got, err := ProviderOf(c.provider).At(c.typed)
		if err != nil {
			got = err.Error()
		}
		if got != c.want && (err == nil || !strings.Contains(got, c.want)) || strings.Contains(got, "secret") {
			t.Errorf("%s at %q: %s, want %s", c.provider, c.typed, got, c.want)
		}
	}
	for _, p := range Providers {
		if p.Base != "" && !strings.HasPrefix(p.Base, "https://") || p.Keys != "" && !strings.HasPrefix(p.Keys, "https://") {
			t.Error(p)
		}
	}
}

// The lists as each cloud writes them.
func TestWhatACloudLists(t *testing.T) {
	for _, c := range []struct {
		provider, list string
		want           Model
	}{
		{"anthropic", `{"data":[{"type":"model","id":"claude-x","display_name":"Claude X","created_at":"2026-09-01T00:00:00Z","max_input_tokens":1000000,"capabilities":{"image_input":{"supported":true},"batch":{"supported":true}}}],"has_more":false}`,
			Model{ID: "claude-x", Context: 1000000, Vision: true, Kind: "chat"}},
		{"gemini", `{"object":"list","data":[{"id":"models/gemini-9-pro","object":"model","owned_by":"google"}]}`, Model{ID: "gemini-9-pro", Kind: "chat"}},
		{"together", `[{"id":"maker/m-70b","object":"model","type":"chat","context_length":131072}]`, Model{ID: "maker/m-70b", Context: 131072, Kind: "chat"}},
		{"together", `[{"id":"maker/painter","object":"model","type":"image"}]`, Model{ID: "maker/painter", Kind: "image"}},
		{"mistral", `{"object":"list","data":[{"id":"mistral-x","capabilities":{"completion_chat":true,"vision":true},"max_context_length":262144}]}`, Model{ID: "mistral-x", Context: 262144, Vision: true, Kind: "chat"}},
		{"mistral", `{"object":"list","data":[{"id":"moderator","capabilities":{"completion_chat":false,"vision":false},"max_context_length":32768}]}`, Model{ID: "moderator", Context: 32768, Kind: "other"}},
		{"openrouter", `{"data":[{"id":"maker/m","context_length":1050000,"architecture":{"input_modalities":["text","image"]}}]}`, Model{ID: "maker/m", Context: 1050000, Vision: true, Kind: "chat"}},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") == "" && r.Header.Get("X-Api-Key") == "" {
				w.WriteHeader(401)
				return
			}
			fmt.Fprint(w, c.list)
		}))
		s, err := ProviderOf(c.provider).Open(t.Context(), srv.URL+"/v1", "key")
		srv.Close()
		if err != nil || len(s.Models) != 1 {
			t.Error(c.provider, err, s.Models)
			continue
		}
		m := s.Models[0]
		if m.ID != c.want.ID || m.Context != c.want.Context || m.Vision != c.want.Vision || m.Kind != c.want.Kind || !s.Cloud || !m.Loaded {
			t.Errorf("%s: got %+v, want %+v", c.provider, m, c.want)
		}
	}
}

func TestACloudThatIsNone(t *testing.T) {
	for want, answer := range map[string]http.HandlerFunc{
		"isn't a list of models": func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "<html>Welcome</html>") },
		"lists no models":        func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"object":"list","data":[]}`) },
		"answered 500":           func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) },
		"answered 302":           func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", 302) },
		"is an Inferyard gateway": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Server", "Inferyard/1")
			fmt.Fprint(w, `{"data":[{"id":"m"}]}`)
		},
		"it doesn't accept this key": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(403)
			fmt.Fprint(w, `{"message":"Missing API key"}`)
		},
	} {
		srv := httptest.NewServer(answer)
		_, err := ProviderOf("other").Open(t.Context(), srv.URL+"/v1", "key")
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %s", err, want)
		}
	}
	if _, err := ProviderOf("other").Open(t.Context(), "http://127.0.0.1:1/v1", "key"); err == nil || !strings.Contains(err.Error(), "can't be reached") {
		t.Error(err)
	}
}

func TestAnotherCloudIsAskedWhatItSpeaks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"m"}]}`)
		case "/v1/messages":
			w.WriteHeader(400)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	s, err := ProviderOf("other").Open(t.Context(), srv.URL+"/v1", "")
	if err != nil || !slices.Equal(s.APIs, []string{"messages"}) {
		t.Fatal(err, s.APIs)
	}
}

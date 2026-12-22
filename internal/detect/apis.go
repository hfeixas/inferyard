package detect

import (
	"bytes"
	"context"
	"net/http"
	"time"
)

// Speaks reports which APIs a server answers natively. It sends an empty request, which no engine runs: one that knows
// the address says what is missing, one that doesn't says there is no such address.
func Speaks(ctx context.Context, s Server) []string {
	apis := []string{}
	for _, a := range [][2]string{{"chat", "/v1/chat/completions"}, {"messages", "/v1/messages"}, {"responses", "/v1/responses"}, {"embeddings", "/v1/embeddings"}} {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		res, err := post(ctx, client, s, a[1], []byte("{}"))
		if err == nil {
			res.Body.Close()
			if res.StatusCode == 400 || res.StatusCode == 422 {
				apis = append(apis, a[0])
			}
		}
		cancel()
	}
	if len(apis) == 0 {
		return []string{"chat"}
	}
	return apis
}

// post asks a server something, and once more when the connection is dropped: what is learned here is kept, so a hiccup
// must not cost a server one of its APIs, or a model its place.
func post(ctx context.Context, by *http.Client, s Server, path string, body []byte) (res *http.Response, err error) {
	for range 2 {
		var req *http.Request
		if req, err = http.NewRequestWithContext(ctx, "POST", s.URL(path), bytes.NewReader(body)); err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Anthropic-Version", "2023-06-01")
		Sign(req.Header, s.Key)
		if res, err = by.Do(req); err == nil {
			return res, nil
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(200 * time.Millisecond):
		}
	}
	return nil, err
}

// Sign puts a server's key where it may look for it: OpenAI's way and Claude's.
func Sign(h http.Header, key string) {
	if key != "" {
		h.Set("Authorization", "Bearer "+key)
		h.Set("X-Api-Key", key)
	}
}

// Refresh reads again how busy a server is.
func Refresh(ctx context.Context, s *Server) (answers bool) {
	if s.Load == nil {
		return true
	}
	var l *Load
	if s.asked {
		l = known(s.Engine).load(ctx, s)
		answers = l != nil
	} else {
		var r reply
		r, answers = get(ctx, s.URL("/metrics"), s.Key)
		_, l = metricsOf(r)
	}
	if l != nil {
		l.Slots = first(l.Slots, s.Load.Slots)
		s.Load = l
	}
	return answers
}

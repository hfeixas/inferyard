package detect

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// Speaks reports which APIs a server answers natively. It sends an empty request, which no engine runs: one that knows
// the address says what is missing, one that doesn't says there is no such address.
func Speaks(ctx context.Context, s Server) []string {
	apis := []string{}
	for _, a := range [][2]string{{"chat", "/v1/chat/completions"}, {"messages", "/v1/messages"}, {"responses", "/v1/responses"}, {"embeddings", "/v1/embeddings"}} {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "POST", s.URL(a[1]), strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Anthropic-Version", "2023-06-01")
		if s.Key != "" {
			req.Header.Set("Authorization", "Bearer "+s.Key)
		}
		res, err := client.Do(req)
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

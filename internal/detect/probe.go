package detect

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

var asker = &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}

// Answers sends one real request, for a few tokens, to see that the server answers for a model and doesn't only list
// it. The caller decides when that is polite: never while it is busy, nor for a model it would have to load. It returns
// the API it answered in.
func Answers(ctx context.Context, s Server, model string, tokens int) (api string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]any{"model": model, "max_tokens": tokens, "messages": []any{map[string]string{"role": "user", "content": "Hi"}}})
	why := ""
	for _, a := range [][2]string{{"chat", "/v1/chat/completions"}, {"messages", "/v1/messages"}} { // a proxy may speak Anthropic's alone
		req, err := http.NewRequestWithContext(ctx, "POST", s.URL(a[1]), bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Anthropic-Version", "2023-06-01")
		if s.Key != "" {
			req.Header.Set("Authorization", "Bearer "+s.Key)
		}
		res, err := asker.Do(req)
		if err != nil {
			return "", fmt.Errorf("It lists %s but didn't answer a test request.", model)
		}
		said, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
		res.Body.Close()
		if res.StatusCode != 404 && res.StatusCode < 500 {
			return a[0], nil
		}
		why = fmt.Sprintf("%d: %s", res.StatusCode, brief(said))
		if res.StatusCode != 404 {
			break
		}
	}
	return "", fmt.Errorf("It lists %s but answered a test request with %s", model, why)
}

func brief(body []byte) string {
	var e struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	text := string(body)
	if json.Unmarshal(body, &e) == nil {
		var inner struct{ Message string }
		if json.Unmarshal(e.Error, &inner) == nil && inner.Message != "" {
			text = inner.Message
		} else if e.Message != "" {
			text = e.Message
		}
	}
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > 160 {
		text = string(r[:160]) + "…"
	}
	return text
}

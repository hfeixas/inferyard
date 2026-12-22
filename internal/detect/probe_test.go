package detect

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// What a check finds is kept, so one dropped connection must cost a server nothing.
func TestADroppedConnectionIsTriedAgain(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" { // an agent that runs on this machine, asking what this is
			return
		}
		if n.Add(1)%2 == 1 {
			c, _, _ := http.NewResponseController(w).Hijack()
			c.Close()
			return
		}
		if body, _ := io.ReadAll(r.Body); string(body) == "{}" {
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	s := Server{Base: srv.URL, Key: "k"}
	if apis := Speaks(t.Context(), s); len(apis) != 4 {
		t.Errorf("found only %v", apis)
	}
	if api, err := Answers(t.Context(), s, "m", 1); err != nil || api != "chat" {
		t.Error(api, err)
	}
	srv.Close()
	if _, err := Answers(t.Context(), s, "m", 1); err == nil {
		t.Error("a server that is gone answered")
	}
}

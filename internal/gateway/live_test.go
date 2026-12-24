package gateway

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type liveReply struct {
	Now      time.Time
	Active   []Record
	Requests []Record
}

func (y *yard) live(query string) (liveReply, string) {
	y.t.Helper()
	res, text := y.send("GET", "/api/live"+query, "", y.admin()...)
	var out liveReply
	if res.StatusCode != 200 || json.Unmarshal([]byte(text), &out) != nil || out.Now.IsZero() || out.Active == nil || out.Requests == nil {
		y.t.Fatal(res.StatusCode, text)
	}
	return out, text
}

func TestLiveEventsOnlyForAdmin(t *testing.T) {
	y := newYard(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	listen := func(key string) *bufio.Scanner {
		req, _ := http.NewRequestWithContext(ctx, "GET", y.url+"/api/events", nil)
		req.Header.Set("Authorization", "Bearer "+key)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return bufio.NewScanner(res.Body)
	}
	admin, client := listen(y.own.Admin), listen(y.key)
	y.post("/v1/chat/completions", `{"model":"missing","messages":[]}`)
	sawRouting := func(scan *bufio.Scanner) bool {
		found := false
		for scan.Scan() {
			switch scan.Text() {
			case "event: routing":
				found = true
			case "event: request":
				return found
			}
		}
		t.Fatalf("no completion: %v", scan.Err())
		return false
	}
	if !sawRouting(admin) || sawRouting(client) {
		t.Error("only an admin should see in-flight decisions")
	}
}

func TestLiveQueueAndCancellation(t *testing.T) {
	y := newYard(t)
	if res, _ := y.send("GET", "/api/live", ""); res.StatusCode != 401 {
		t.Fatalf("a client key could read the whole gateway: %d", res.StatusCode)
	}
	y.engine("box", []string{"m"}, 3, func(http.ResponseWriter, *http.Request) { t.Error("a waiting request was sent") })
	y.rule(machineScope("box"), Limits{AtOnce: 1})
	place := y.g.gate.queue(server(y.g.store.Limits(), y.g.fleet.backends()[0]), func() need { return need{} })
	defer place.drop()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "POST", "/v1/chat/completions", strings.NewReader(ask))
	req.Header.Set("Authorization", "Bearer "+y.key)
	done := make(chan struct{})
	go func() {
		defer close(done)
		y.g.ask("chat")(httptest.NewRecorder(), req)
	}()
	var waiting Record
	eventually(t, "a queued attempt", func() bool {
		out, text := y.live("?active=1")
		if len(out.Active) != 1 || len(out.Active[0].Hops) == 0 {
			return false
		}
		waiting = out.Active[0]
		if !waiting.Queued || waiting.Status != 0 || waiting.Hops[0].Slots != 3 || strings.Contains(text, `"endMs"`) {
			t.Fatal(text)
		}
		return true
	})
	cancel()
	<-done
	out, text := y.live("")
	if len(out.Active) != 0 || len(out.Requests) != 1 || !strings.Contains(text, `"endMs"`) {
		t.Fatal(text)
	}
	r := out.Requests[0]
	if r.TraceID != waiting.TraceID || r.Status != 499 || len(r.Hops) != 1 || r.Hops[0].What != "cancelled" || r.Hops[0].EndMs > r.Ms {
		t.Fatal(text)
	}
	// A preferred deployment with that same concurrency limit can be passed over by Auto, not attempted twice.
	y.engine("other", []string{"fallback"}, 2, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"choices":[]}`) })
	if err := y.g.store.SetAuto("code", "box", "other"); err != nil {
		t.Fatal(err)
	}
	if res, body := y.post("/v1/chat/completions", model("auto:code")); res.StatusCode != 200 {
		t.Fatal(res.StatusCode, body)
	}
	r = y.last()
	if r.Route != "auto:code" || len(r.Hops) != 1 || r.Hops[0].Machine != "other" || len(r.Path) != 1 || r.Path[0].Machine != "box" ||
		!r.Path[0].Skipped || r.Path[0].Place == "" || r.Path[0].Slots != 3 || !strings.Contains(r.Path[0].What, "already has") {
		t.Fatalf("Auto decision: %+v", r)
	}
}

func TestLiveRetryFallbackAndRestart(t *testing.T) {
	y := newYard(t)
	y.engine("box", []string{"big"}, 3, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"temperature"`) {
			http.Error(w, `{"error":{"code":"unsupported_parameter","param":"temperature","message":"private-error"}}`, 400)
			return
		}
		http.Error(w, "private-refusal", 503)
	})
	y.engine("cloud", []string{"small"}, 4, func(w http.ResponseWriter, r *http.Request) {
		sse(w, `{"choices":[{"delta":{"reasoning_content":"private-thought","tool_calls":[{"index":0,"id":"private-id","function":{"name":"mcp__private-box__read","arguments":"private-args"}}]}}]}`, `{"choices":[{"delta":{"content":"private-answer"}}]}`, stop, "[DONE]")
	})
	if err := y.g.store.SetAlias(Alias{Name: "work-*", Targets: []string{"big", "small"}}); err != nil {
		t.Fatal(err)
	}
	res, body := y.post("/v1/chat/completions", `{"model":"work-today","temperature":0.3,"stream":true,"messages":[{"role":"user","content":"private-input"}]}`)
	if res.StatusCode != 200 || !strings.Contains(body, "private-answer") {
		t.Fatal(res.StatusCode, body)
	}
	if out, _ := y.live("?active=1"); len(out.Requests)+len(out.Active) != 0 {
		t.Fatal(out)
	}
	y.stop()
	log, err := openLedger(y.dir, func(Record) {})
	if err != nil {
		t.Fatal(err)
	}
	defer log.file.Close()
	w := httptest.NewRecorder()
	(&Gateway{ledger: log}).live(w, httptest.NewRequest("GET", "/api/live", nil))
	var out liveReply
	if json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Requests) != 1 || strings.Contains(w.Body.String(), "private-") || strings.Contains(w.Body.String(), y.key) {
		t.Fatal(w.Body)
	}
	r := out.Requests[0]
	id, err := hex.DecodeString(r.TraceID)
	if err != nil || len(id) != 16 || r.TraceID != strings.ToLower(r.TraceID) || r.Route != "work-*" || r.Context != 1000 || r.Tries != 1 || !r.Reasoning || r.ToolCalls != 1 || r.MCPCalls != 1 {
		t.Fatalf("replayed request: %+v", r)
	}
	if len(r.Hops) != 3 || r.Hops[0].Status != 400 || r.Hops[0].What != "retried" || r.Hops[1].Status != 503 || r.Hops[1].What != "busy" || r.Hops[2].Status != 200 || !r.Hops[2].Cloud || r.Hops[2].What != "answered" {
		t.Fatalf("attempts: %+v", r.Hops)
	}
	end := 0
	for _, h := range r.Hops {
		if h.StartMs < end || h.StartMs > h.EndMs || h.EndMs > r.Ms {
			t.Fatalf("non-sequential fallback: %+v", r)
		}
		end = h.EndMs
	}
}

func TestLiveParallelAttempts(t *testing.T) {
	y := newYard(t)
	y.g.health.patience = 100 * time.Millisecond
	hold := make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	defer release()
	y.engine("a", []string{"big"}, 3, func(w http.ResponseWriter, r *http.Request) {
		<-hold
		io.WriteString(w, `{"choices":[]}`)
	})
	y.engine("b", []string{"small"}, 3, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	if err := y.g.store.SetAlias(Alias{Name: "work", Targets: []string{"big", "small"}}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		y.post("/v1/chat/completions", `{"model":"work"}`)
	}()
	var pending *Record
	eventually(t, "two attempts at once", func() bool {
		y.g.ledger.mu.Lock()
		defer y.g.ledger.mu.Unlock()
		for _, r := range y.g.running {
			if len(r.Hops) == 2 {
				pending = r
				return true
			}
		}
		return false
	})
	release()
	<-done
	if pending.Status != 0 || pending.Hops[0].What != "" || pending.Hops[1].What != "" {
		t.Fatalf("a snapshot changed after it was published: %+v", pending)
	}
	out, text := y.live("")
	if len(out.Active) != 0 || len(out.Requests) != 1 || len(out.Requests[0].Hops) != 2 {
		t.Fatal(text)
	}
	a, b := out.Requests[0].Hops[0], out.Requests[0].Hops[1]
	if a.What != "answered" || b.What != "superseded" || a.StartMs >= b.StartMs || b.StartMs > a.EndMs || b.EndMs < b.StartMs {
		t.Fatal(text)
	}
}

func TestLiveRefusals(t *testing.T) {
	received := make(chan []byte, 8)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- body
		io.WriteString(w, `{}`)
	}))
	defer collector.Close()
	traceEnv(t, collector.URL)
	y := newYard(t)
	y.engine("box", []string{"m"}, 2, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"private-upstream"}}`, 400)
	})
	if res, body := y.post("/v1/chat/completions", ask); res.StatusCode != 400 || !strings.Contains(body, "private-upstream") {
		t.Fatalf("the caller lost its own error: %d %s", res.StatusCode, body)
	}
	if res, body := y.post("/v1/chat/completions", model("missing")); res.StatusCode != 404 {
		t.Fatal(res.StatusCode, body)
	}
	_, key, err := y.g.store.AddKey("restricted", Limits{Models: []string{"other"}})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if res, body := y.post("/v1/chat/completions", ask, "Authorization", "Bearer "+key); res.StatusCode != 403 {
			t.Fatal(res.StatusCode, body)
		}
	}
	out, text := y.live("")
	if len(out.Active) != 0 || len(out.Requests) != 3 || out.Requests[0].Limit != "models" || strings.Contains(text, "private-upstream") {
		t.Fatal(text)
	}
	y.stop()
	close(received)
	ids := map[string]bool{}
	for body := range received {
		id := decodeTrace(t, body, "inferyard")[0].TraceID
		if ids[id] {
			t.Fatal("double export", id)
		}
		ids[id] = true
	}
	if len(ids) != 4 {
		t.Fatalf("each refusal needs its own span, even when omitted from the log: %v", ids)
	}
	for _, r := range out.Requests {
		if !ids[r.TraceID] {
			t.Fatalf("no span for %+v", r)
		}
	}
}

func TestLiveWindow(t *testing.T) {
	now := time.Now()
	g := &Gateway{ledger: &ledger{all: []Record{
		{At: now.Add(-time.Minute), Status: 500, Error: "private-response", Why: "code: it brings a coding tool, private-name"},
		{At: now.Add(-2 * time.Hour), Status: 200, Ms: int((110 * time.Minute).Milliseconds())},
		{At: now.Add(-31 * time.Minute), Status: 200},
		{At: now.Add(-time.Second), Status: 200, Hops: []Hop{{Status: 200, What: "answered"}}},
	}}}
	w := httptest.NewRecorder()
	g.live(w, httptest.NewRequest("GET", "/api/live", nil))
	var out liveReply
	if json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Requests) != 3 || out.Requests[1].Ms == 0 || out.Requests[2].Status != 500 || !strings.Contains(w.Body.String(), `"endMs":0`) || strings.Contains(w.Body.String(), "private-") {
		t.Fatal(w.Body)
	}
}

package gateway

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func traceEnv(t *testing.T, base string) {
	t.Helper()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", base)
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
}

type receivedAttr struct {
	Key   string
	Value struct {
		StringValue, IntValue string
		BoolValue             *bool
	}
}

type receivedSpan struct {
	Name, TraceID, SpanID, ParentSpanID string
	StartTimeUnixNano, EndTimeUnixNano  string
	Kind                                int
	Status                              struct{ Code int }
	Attributes                          []receivedAttr
}

func decodeTrace(t *testing.T, body []byte, service string) []receivedSpan {
	t.Helper()
	var batch struct {
		ResourceSpans []struct {
			Resource   struct{ Attributes []receivedAttr }
			ScopeSpans []struct{ Spans []receivedSpan }
		}
	}
	if err := json.Unmarshal(body, &batch); err != nil {
		t.Fatal(err)
	}
	if len(batch.ResourceSpans) != 1 || len(batch.ResourceSpans[0].ScopeSpans) != 1 {
		t.Fatalf("wrong OTLP envelope: %s", body)
	}
	resource := batch.ResourceSpans[0]
	if a := resource.Resource.Attributes; len(a) != 1 || a[0].Key != "service.name" || a[0].Value.StringValue != service {
		t.Fatalf("wrong OTLP resource: %+v", a)
	}
	return resource.ScopeSpans[0].Spans
}

func TestOTLPExport(t *testing.T) {
	const private = "private-value"
	var body []byte
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/ingest" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("expected OTLP/HTTP JSON on the signal-specific endpoint")
		}
		if r.Header.Get("Authorization") != "Bearer a+b,c=" || r.Header.Get("X-Tenant") != "one" || r.Header.Get("X-Other") != "" {
			t.Error("wrong percent-decoding or header precedence")
		}
		body, _ = io.ReadAll(r.Body)
		io.WriteString(w, `{}`)
	}))
	traceEnv(t, collector.URL+"/unused")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", collector.URL+"/ingest")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "X-Other=unused")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS", "Authorization=Bearer%20a+b%2Cc=, X-Tenant=one")
	t.Setenv("OTEL_SERVICE_NAME", "my-yard")
	r := Record{
		TraceID: "0123456789abcdef0123456789abcdef", At: time.Unix(1750000000, 987654321), Ms: 120, FirstMs: 90,
		Client: private, Asked: private, Machine: private, Model: private, Place: private, Route: private,
		Key: private, Agent: private, Run: private, Task: private, Talk: private, Why: private, Error: private,
		Status: 200, In: 243, Cached: 60, Out: 34, Context: 4096, ReasoningTokens: 11, Reasoning: true,
		Tools: true, ToolCalls: 3, MCPCalls: 2, Path: []Step{{What: private}},
		Hops: []Hop{
			{StartMs: 0, EndMs: 0, Status: 503, What: "busy", Busy: 2, Slots: 2},
			{StartMs: 3, EndMs: 67, What: "superseded"},
			{StartMs: 40, EndMs: 56, What: private, Machine: private, Place: private, Model: private},
			{StartMs: 60, EndMs: 120, Status: 200, What: "interrupted"},
		},
	}
	e := newTraceExporter(slog.New(slog.DiscardHandler))
	e.emit(r)
	e.close(time.Second)
	collector.Close()
	if bytes.Contains(body, []byte(private)) || bytes.Contains(body, []byte("Bearer")) {
		t.Fatal("a label, error, identifier or credential escaped into a trace")
	}
	spans := decodeTrace(t, body, "my-yard")
	if len(spans) != 5 || spans[0].Kind != 2 || spans[0].ParentSpanID != "" || spans[0].Name != "inferyard.inference" {
		t.Fatalf("expected a server span and four actual attempts: %+v", spans)
	}
	ids := map[string]bool{}
	for i, s := range spans {
		id, err := hex.DecodeString(s.SpanID)
		if err != nil || len(id) != 8 || s.SpanID == "0000000000000000" || ids[s.SpanID] || s.TraceID != r.TraceID {
			t.Fatalf("invalid span identity: %+v", s)
		}
		ids[s.SpanID] = true
		start, end := 0, r.Ms
		if i > 0 {
			if s.Kind != 3 || s.ParentSpanID != spans[0].SpanID {
				t.Fatalf("unlinked upstream attempt: %+v", s)
			}
			start, end = r.Hops[i-1].StartMs, r.Hops[i-1].EndMs
		}
		nanos := func(ms int) string {
			return strconv.FormatInt(r.At.Add(time.Duration(ms)*time.Millisecond).UnixNano(), 10)
		}
		if s.StartTimeUnixNano != nanos(start) || s.EndTimeUnixNano != nanos(end) || s.Status.Code != []int{2, 2, 0, 2, 2}[i] {
			t.Errorf("wrong timing or outcome for span %d: %+v", i, s)
		}
	}
	counts := map[string]string{
		"gen_ai.usage.input_tokens": "243", "gen_ai.usage.cache_read.input_tokens": "60", "gen_ai.usage.output_tokens": "34",
		"gen_ai.usage.reasoning.output_tokens": "11", "inferyard.context_tokens": "4096", "inferyard.ttft_ms": "90",
		"inferyard.tool_calls": "3", "inferyard.mcp_calls": "2", "http.response.status_code": "200",
	}
	flags := map[string]bool{"inferyard.reasoning": true, "inferyard.failed": true, "inferyard.cancelled": false}
	for _, a := range spans[0].Attributes {
		if want, ok := counts[a.Key]; ok && a.Value.IntValue == want {
			delete(counts, a.Key)
		}
		if want, ok := flags[a.Key]; ok && a.Value.BoolValue != nil && *a.Value.BoolValue == want {
			delete(flags, a.Key)
		}
	}
	if len(counts)+len(flags) != 0 {
		t.Errorf("missing or incorrect measurements: %v %v", counts, flags)
	}
}

func TestOTLPServe(t *testing.T) {
	var body []byte
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/collector/v1/traces" || r.Header.Get("X-Tenant") != "alpha" {
			t.Error("generic OTLP endpoint or headers ignored")
		}
		body, _ = io.ReadAll(r.Body)
		io.WriteString(w, `{}`)
	}))
	traceEnv(t, collector.URL+"/collector/")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "X-Tenant=alpha")
	y := newYard(t)
	y.engine("unpublished-machine", []string{"unpublished-model"}, 1, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"unpublished-output"}}]}`)
	})
	res, _ := y.post("/v1/chat/completions", `{"model":"unpublished-model","messages":[{"role":"user","content":"unpublished-input"}]}`)
	y.stop()
	collector.Close()
	if res.StatusCode != 200 || bytes.Contains(body, []byte("unpublished")) {
		t.Fatalf("inference failed (%d) or private text was sent", res.StatusCode)
	}
	spans := decodeTrace(t, body, "inferyard")
	if len(spans) != 2 || spans[0].Status.Code != 1 || spans[1].Status.Code != 1 {
		t.Fatalf("expected successful inference and upstream spans: %+v", spans)
	}
	id, err := hex.DecodeString(spans[0].TraceID)
	if err != nil || len(id) != 16 || spans[1].TraceID != spans[0].TraceID {
		t.Fatal("invalid inference trace id")
	}
}

func TestOTLPConfiguration(t *testing.T) {
	traceEnv(t, "")
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	e := newTraceExporter(log)
	e.emit(Record{})
	e.close(time.Second)
	if e != nil || logs.Len() != 0 {
		t.Fatal("export must be opt-in")
	}
	for _, endpoint := range []string{
		"https://user:private@collector", "http://collector", "http://192.168.1.2", "http://localhost.example.com",
		"https://collector?key=private", "https://collector#private", "https://collector:65536", "file:///tmp/private", "//collector",
	} {
		t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", endpoint)
		if e := newTraceExporter(log); e != nil {
			e.close(time.Second)
			t.Errorf("unsafe endpoint accepted: %q", endpoint)
		}
	}
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "https://collector")
	for _, header := range []string{"Bad Name=private", "X=one%0D%0AInjected:private", "X=private%", "Host=private", "Content-Type=text/plain", "Authorization=private,authorization=x"} {
		t.Setenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS", header)
		if e := newTraceExporter(log); e != nil {
			e.close(time.Second)
			t.Errorf("unsafe header accepted: %q", header)
		}
	}
	if logs.Len() == 0 || strings.Contains(logs.String(), "private") {
		t.Fatal("configuration errors should warn without including secrets")
	}
}

func TestOTLPCollectorErrors(t *testing.T) {
	var sent, redirected atomic.Int32
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/private/v1/traces" {
			redirected.Add(1)
		} else if sent.Add(1) == 1 {
			http.Redirect(w, r, "/moved", http.StatusTemporaryRedirect)
		} else {
			http.Error(w, "private error message", http.StatusBadGateway)
		}
	}))
	traceEnv(t, collector.URL+"/private")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=private")
	var logs bytes.Buffer
	e := newTraceExporter(slog.New(slog.NewTextHandler(&logs, nil)))
	for range 2 {
		e.emit(Record{TraceID: "0123456789abcdef0123456789abcdef", At: time.Now(), Status: 499})
	}
	e.close(time.Second)
	collector.Close()
	if redirected.Load() != 0 || sent.Load() != 2 || logs.Len() == 0 || strings.Contains(logs.String(), "private") {
		t.Fatal("collector errors must not redirect, leak data or stop later deliveries")
	}
}

func TestOTLPSlowCollector(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer collector.Close()
	defer close(release)
	traceEnv(t, collector.URL)
	e := newTraceExporter(slog.New(slog.DiscardHandler))
	r := Record{TraceID: "0123456789abcdef0123456789abcdef", At: time.Now(), Status: 200}
	e.emit(r)
	select {
	case <-entered:
	case <-time.After(time.Second):
		e.close(time.Millisecond)
		t.Fatal("collector never received the trace")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 1024 {
			e.emit(r)
		}
		e.close(20 * time.Millisecond)
		e.emit(r) // a late handler after a forced shutdown
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("a stalled collector held up inference or exceeded the shutdown budget")
	}
}

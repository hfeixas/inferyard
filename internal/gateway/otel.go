package gateway

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Only Serve starts an exporter. Like the ledger, its queue takes a finished record, never a request or response body.
type traceExporter struct {
	mu     sync.Mutex
	closed bool
	queue  chan Record
	done   chan struct{}
	cancel context.CancelFunc
}

func newTraceExporter(log *slog.Logger) *traceExporter {
	full := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"))
	endpoint := cmp.Or(full, strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")))
	if endpoint == "" {
		return nil
	}
	at := traceEndpoint(endpoint, full == "")
	headers := traceHeaders(cmp.Or(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS"), os.Getenv("OTEL_EXPORTER_OTLP_HEADERS")))
	if at == "" || headers == nil {
		log.Warn("OpenTelemetry trace export is off: check the endpoint and headers")
		return nil
	}
	service := cmp.Or(strings.TrimSpace(os.Getenv("OTEL_SERVICE_NAME")), "inferyard")
	ctx, cancel := context.WithCancel(context.Background()) // shutdown still has answers to send
	e := &traceExporter{queue: make(chan Record, 128), done: make(chan struct{}), cancel: cancel}
	go e.run(ctx, log, at, headers, service)
	return e
}

func traceEndpoint(endpoint string, base bool) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(endpoint, "?#") || strings.HasSuffix(u.Host, ":") {
		return ""
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return ""
		}
	}
	switch u.Scheme {
	case "https":
	case "http":
		// A collector on this machine can take plain HTTP. Don't ask DNS where that is.
		if strings.EqualFold(u.Hostname(), "localhost") {
			u.Host = net.JoinHostPort("127.0.0.1", cmp.Or(u.Port(), "80"))
		} else if !net.ParseIP(u.Hostname()).IsLoopback() {
			return ""
		}
	default:
		return ""
	}
	if base {
		u = u.JoinPath("v1/traces")
	}
	return u.String()
}

var traceHeaderName = regexp.MustCompile("^[a-zA-Z0-9!#$%&'*+.^_`|~-]+$")

func traceHeaders(raw string) http.Header {
	h := http.Header{"Content-Type": {"application/json"}}
	if raw == "" {
		return h
	}
	for pair := range strings.SplitSeq(raw, ",") {
		name, encoded, ok := strings.Cut(pair, "=")
		name = http.CanonicalHeaderKey(strings.TrimSpace(name))
		value, err := url.PathUnescape(strings.TrimSpace(encoded)) // a literal + isn't a space
		if !ok || !traceHeaderName.MatchString(name) || h[name] != nil || err != nil || strings.IndexFunc(value, func(r rune) bool { return r < ' ' || r == 127 }) >= 0 {
			return nil
		}
		switch name {
		case "Host", "Connection", "Content-Encoding", "Content-Length", "Expect", "Proxy-Authorization", "Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade":
			return nil
		}
		h.Set(name, value)
	}
	return h
}

func (e *traceExporter) emit(r Record) {
	if e == nil {
		return
	}
	// A handler can outlive a forced shutdown. Never race a send against closing the queue.
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.closed {
		select {
		case e.queue <- r:
		default: // a slow collector must not hold up inference
		}
	}
}

func (e *traceExporter) close(wait time.Duration) {
	if e == nil {
		return
	}
	e.mu.Lock()
	if !e.closed {
		e.closed = true
		close(e.queue)
	}
	e.mu.Unlock()
	deadline := time.AfterFunc(wait, e.cancel)
	<-e.done
	deadline.Stop()
	e.cancel()
}

func (e *traceExporter) run(ctx context.Context, log *slog.Logger, at string, headers http.Header, service string) {
	defer close(e.done)
	const timeout = 2 * time.Second
	client := &http.Client{
		// No proxy from the environment, including for loopback. Never forward the collector's credentials.
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: timeout}).DialContext,
			TLSHandshakeTimeout: timeout, IdleConnTimeout: time.Minute,
			MaxResponseHeaderBytes: 64 << 10, DisableCompression: true,
		},
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	var warned time.Time
	for r := range e.queue {
		if ctx.Err() != nil {
			return
		}
		if !postTrace(ctx, client, at, headers, traceJSON(service, &r)) && ctx.Err() == nil && time.Since(warned) >= time.Minute {
			// Neither an error (which can quote the URL) nor the collector's reply belongs in the log.
			log.Warn("an OpenTelemetry trace couldn't be delivered")
			warned = time.Now()
		}
	}
}

func postTrace(ctx context.Context, client *http.Client, at string, headers http.Header, body []byte) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, at, bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header = headers.Clone()
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false
	}
	var reply struct {
		PartialSuccess struct{ RejectedSpans json.Number }
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&reply)
	return err == io.EOF || err == nil && (reply.PartialSuccess.RejectedSpans == "" || reply.PartialSuccess.RejectedSpans == "0")
}

// OTLP/HTTP JSON uses hex ids, integer enums and decimal strings for 64-bit quantities.
type traceSpan struct {
	TraceID      string      `json:"traceId"`
	SpanID       string      `json:"spanId"`
	ParentSpanID string      `json:"parentSpanId,omitempty"`
	Name         string      `json:"name"`
	Kind         int         `json:"kind"`
	Start        int64       `json:"startTimeUnixNano,string"`
	End          int64       `json:"endTimeUnixNano,string"`
	Attributes   []traceAttr `json:"attributes"`
	Status       traceStatus `json:"status"`
}

type traceStatus struct {
	Code int `json:"code"` // unset for cancellation, 1 for OK, 2 for error
}

type traceAttr struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

func traceInt(key string, n int) traceAttr {
	return traceAttr{key, struct {
		N int `json:"intValue,string"`
	}{n}}
}

func traceBool(key string, b bool) traceAttr {
	return traceAttr{key, struct {
		B bool `json:"boolValue"`
	}{b}}
}

func spanID() string {
	var id [8]byte
	for id == [8]byte{} {
		rand.Read(id[:])
	}
	return hex.EncodeToString(id[:])
}

// A closed list of measurements. Apart from the gateway-generated trace id, no string from the record goes on the wire:
// even an asked-for model, an error or a label can contain arbitrary client text.
func traceJSON(service string, r *Record) []byte {
	at := func(ms int) int64 { return r.At.UnixNano() + int64(ms)*int64(time.Millisecond) }
	spans := make([]traceSpan, 1+len(r.Hops))
	root := &spans[0]
	*root = traceSpan{
		TraceID: r.TraceID, SpanID: spanID(), Name: "inferyard.inference", Kind: 2,
		Start: at(0), End: at(r.Ms),
		Attributes: []traceAttr{
			traceInt("http.response.status_code", r.Status),
			traceInt("gen_ai.usage.input_tokens", r.In),
			traceInt("gen_ai.usage.cache_read.input_tokens", r.Cached),
			traceInt("gen_ai.usage.output_tokens", r.Out),
			traceInt("gen_ai.usage.reasoning.output_tokens", r.ReasoningTokens),
			traceInt("inferyard.context_tokens", r.Context),
			traceInt("inferyard.ttft_ms", r.FirstMs),
			traceInt("inferyard.tool_calls", r.ToolCalls),
			traceInt("inferyard.mcp_calls", r.MCPCalls),
			traceInt("inferyard.hops", len(r.Hops)),
			traceBool("inferyard.tools", r.Tools),
			traceBool("inferyard.reasoning", r.Reasoning),
			traceBool("inferyard.queued", r.Queued),
			traceBool("inferyard.limited", r.Limit != ""),
			traceBool("inferyard.cancelled", r.Status == 499),
			traceBool("inferyard.failed", r.failed()),
		},
	}
	if r.failed() {
		root.Status.Code = 2
	} else if r.Status != 499 {
		root.Status.Code = 1
	}
	for i, h := range r.Hops {
		s := &spans[i+1]
		*s = traceSpan{
			TraceID: r.TraceID, SpanID: spanID(), ParentSpanID: root.SpanID, Name: "inferyard.upstream", Kind: 3,
			Start: at(h.StartMs), End: at(h.EndMs),
			Attributes: []traceAttr{
				traceInt("inferyard.attempt", i+1),
				traceInt("inferyard.slots", h.Slots),
				traceInt("inferyard.busy", h.Busy),
			},
		}
		root.End = max(root.End, s.End)
		if h.Status != 0 {
			s.Attributes = append(s.Attributes, traceInt("http.response.status_code", h.Status))
		}
		switch h.What {
		case "cancelled", "superseded":
			s.Attributes = append(s.Attributes, traceBool("inferyard."+h.What, true))
		case "interrupted", "limited", "retried", "failed":
			s.Status.Code = 2
			s.Attributes = append(s.Attributes, traceBool("inferyard."+h.What, true))
		default:
			if h.Status == 200 {
				s.Status.Code = 1
			} else {
				s.Status.Code = 2
			}
		}
	}
	data, _ := json.Marshal(map[string]any{"resourceSpans": []any{map[string]any{
		"resource": map[string]any{"attributes": []traceAttr{{"service.name", map[string]string{"stringValue": service}}}},
		"scopeSpans": []any{map[string]any{
			"scope": map[string]string{"name": "inferyard"}, "spans": spans,
		}},
	}}})
	return data
}

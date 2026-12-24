package e2e

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// collector is a fake OTLP/HTTP trace receiver.
type collector struct {
	mu    sync.Mutex
	spans []*tracepb.Span
	names map[string]bool // service.name of every resource seen
}

// newCollector starts a collector and returns it with its base URL, as
// OTEL_EXPORTER_OTLP_ENDPOINT takes it.
func newCollector(t *testing.T) (*collector, string) {
	t.Helper()
	c := &collector{names: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/traces" {
			t.Errorf("collector got %s %s, want POST /v1/traces", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var body io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				t.Errorf("collector: %v", err)
				return
			}
			body = zr
		}
		raw, _ := io.ReadAll(body)
		var req coltracepb.ExportTraceServiceRequest
		if err := proto.Unmarshal(raw, &req); err != nil {
			t.Errorf("collector: decoding %d bytes: %v", len(raw), err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		c.mu.Lock()
		for _, rs := range req.ResourceSpans {
			for _, a := range rs.GetResource().GetAttributes() {
				if a.Key == "service.name" {
					c.names[a.GetValue().GetStringValue()] = true
				}
			}
			for _, ss := range rs.ScopeSpans {
				c.spans = append(c.spans, ss.Spans...)
			}
		}
		c.mu.Unlock()
		out, _ := proto.Marshal(&coltracepb.ExportTraceServiceResponse{})
		w.Header().Set("Content-Type", "application/x-protobuf")
		_, _ = w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return c, srv.URL
}

// named returns the spans called name.
func (c *collector) named(name string) []*tracepb.Span {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []*tracepb.Span
	for _, s := range c.spans {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

func (c *collector) allNames() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, s := range c.spans {
		out = append(out, s.Name)
	}
	return out
}

func TestRequestsAreTracedToTheOTLPEndpoint(t *testing.T) {
	col, endpoint := newCollector(t)
	srv, c := adminSession(t, servertest.DefaultEnv(t).With("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint))
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": true})

	// A caller's trace is joined (W3C traceparent).
	const traceID, parentID = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
	r, err := send(srv.URL, "GET", "/sdk/v1/flags", nil, nil, map[string]string{
		"Authorization": "Bearer " + key, "traceparent": "00-" + traceID + "-" + parentID + "-01"})
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, r, http.StatusOK)
	r, err = send(srv.URL, "POST", "/ofrep/v1/evaluate/flags/new-checkout", map[string]any{"context": map[string]any{}}, nil,
		map[string]string{"Authorization": "Bearer " + key})
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, r, http.StatusOK)
	wantStatus(t, call(t, srv.URL, "GET", "/api/v1/projects", nil, c), http.StatusOK)
	// Streams still flush through the tracing layer.
	s := openStream(t, srv, key, "")
	if ev := s.next(t, 2*time.Second); ev.Event != "snapshot" {
		t.Fatalf("first stream event = %+v, want a snapshot", ev)
	}
	_ = s.resp.Body.Close()

	// Shutting down sends the spans still buffered.
	if res := srv.Stop(t); res.ExitCode != 0 {
		t.Fatalf("exit code %d", res.ExitCode)
	}
	if !col.names["toggler"] {
		t.Errorf("service names %v, want toggler", col.names)
	}

	flags := col.named("GET /sdk/v1/flags")
	if len(flags) != 1 {
		t.Fatalf("%d GET /sdk/v1/flags spans, want 1; got spans %v", len(flags), col.allNames())
	}
	if got := hex.EncodeToString(flags[0].TraceId); got != traceID {
		t.Errorf("trace ID %s, want the caller's %s", got, traceID)
	}
	if got := hex.EncodeToString(flags[0].ParentSpanId); got != parentID {
		t.Errorf("parent span %s, want the caller's %s", got, parentID)
	}
	if flags[0].Kind != tracepb.Span_SPAN_KIND_SERVER {
		t.Errorf("span kind %v, want server", flags[0].Kind)
	}
	// Named by route: the flag key is not in the name.
	if n := len(col.named("POST /ofrep/v1/evaluate/flags/{key}")); n != 1 {
		t.Errorf("%d OFREP spans named by route, want 1; got spans %v", n, col.allNames())
	}
	if n := len(col.named("GET /sdk/v1/stream")); n != 1 {
		t.Errorf("%d stream spans, want 1; got spans %v", n, col.allNames())
	}

	// The API request's Postgres queries are its children.
	projects := col.named("GET /api/v1/projects")
	if len(projects) != 1 {
		t.Fatalf("%d GET /api/v1/projects spans, want 1; got spans %v", len(projects), col.allNames())
	}
	var children int
	for _, q := range col.named("postgres SELECT") {
		if bytes.Equal(q.TraceId, projects[0].TraceId) {
			children++
			if q.Kind != tracepb.Span_SPAN_KIND_CLIENT {
				t.Errorf("query span kind %v, want client", q.Kind)
			}
		}
	}
	if children == 0 {
		t.Errorf("no postgres SELECT spans in the GET /api/v1/projects trace; got spans %v", col.allNames())
	}
}

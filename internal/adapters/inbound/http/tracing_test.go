package http_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

const (
	inboundTraceID = "0af7651916cd43dd8448eb211c80319c"
	inboundSpanID  = "b7ad6b7169203331"
	inboundParent  = "00-" + inboundTraceID + "-" + inboundSpanID + "-01"
)

// traced builds the router with the real W3C propagator and an in-memory span exporter installed as
// the globals the middleware reads, and a logger correlated with the active span.
func traced(t *testing.T) (*fixture, *tracetest.InMemoryExporter, *bytes.Buffer) {
	t.Helper()
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	prevProvider, prevPropagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(prevProvider)
		otel.SetTextMapPropagator(prevPropagator)
		_ = provider.Shutdown(t.Context())
	})
	logs := &bytes.Buffer{}
	f := newFixtureWith(t, func(_ *usecases.Deps, s *inboundhttp.Server) {
		s.Logger = slog.New(telemetry.WithTraceContext(slog.NewJSONHandler(logs, nil)))
	})
	return f, exporter, logs
}

func (f *fixture) withTraceparent(target, traceparent string) answer {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("traceparent", traceparent)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return answer{status: rec.Code, header: rec.Header(), body: rec.Body.Bytes()}
}

func logLines(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		out = append(out, m)
	}
	return out
}

// A request is one server span named after the route pattern (never the raw path, whose ids are
// unbounded), in the trace the caller sent, and its log line carries that trace id.
func TestARequestIsASpanOfTheCallersTraceNamedAfterItsRoutePattern(t *testing.T) {
	f, exporter, logs := traced(t)
	const missing = "/scheduled-shifts/0194f3c2-7b1a-7c3e-8a5d-000000000fff"
	if a := f.withTraceparent(missing, inboundParent); a.status != 404 {
		t.Fatalf("= %d", a.status)
	}
	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("%d spans exported, want 1", len(spans))
	}
	span := spans[0]
	if !strings.Contains(span.Name, "/scheduled-shifts/{id}") || strings.Contains(span.Name, "0194f3c2") {
		t.Errorf("span name = %q, want the route pattern /scheduled-shifts/{id}", span.Name)
	}
	if got := span.SpanContext.TraceID().String(); got != inboundTraceID {
		t.Errorf("trace id = %s, want the caller's %s", got, inboundTraceID)
	}
	if got := span.Parent.SpanID().String(); got != inboundSpanID {
		t.Errorf("parent span = %s, want the caller's %s", got, inboundSpanID)
	}
	lines := logLines(t, logs)
	if len(lines) != 1 || lines[0]["trace_id"] != inboundTraceID || lines[0]["route"] != "/scheduled-shifts/{id}" || lines[0]["span_id"] != span.SpanContext.SpanID().String() {
		t.Fatalf("request log = %v, want one line of the caller's trace and this span", lines)
	}
	for _, key := range []string{"body", "query", "headers", "path"} {
		if _, has := lines[0][key]; has {
			t.Errorf("the request line carries %q", key)
		}
	}
}

// A traceparent that is not valid is ignored: the request starts a trace of its own.
func TestAGarbageTraceparentStartsAFreshTrace(t *testing.T) {
	f, exporter, _ := traced(t)
	f.withTraceparent("/sites/WH1/shift-patterns", "not-a-traceparent")
	spans := exporter.GetSpans()
	if len(spans) != 1 || !spans[0].SpanContext.TraceID().IsValid() || spans[0].SpanContext.TraceID().String() == inboundTraceID || spans[0].Parent.IsValid() {
		t.Fatalf("spans = %v, want one root span with a fresh trace id", spans)
	}
}

// Probes fire every few seconds per pod: neither is traced or logged.
// changed because: fleet observability standard v2 excludes /readyz from spans and request logs too.
func TestProbesAreNeitherTracedNorLogged(t *testing.T) {
	f, exporter, logs := traced(t)
	f.get("/healthz")
	if n := len(exporter.GetSpans()); n != 0 {
		t.Errorf("/healthz exported %d spans", n)
	}
	if n := len(logLines(t, logs)); n != 0 {
		t.Errorf("/healthz wrote %d log lines", n)
	}
	f.get("/readyz")
	if n := len(exporter.GetSpans()); n != 0 {
		t.Errorf("/readyz exported %d spans", n)
	}
	if n := len(logLines(t, logs)); n != 0 {
		t.Errorf("/readyz wrote %d log lines", n)
	}
}

// Associate ids are personal data: neither the span nor the request line carries the raw path.
func TestNoAssociateIdReachesTheSpanOrTheRequestLine(t *testing.T) {
	f, exporter, logs := traced(t)
	f.get("/work-profiles/ASSOC-SECRET-1")
	f.get("/nothing/ASSOC-SECRET-2")
	spans := exporter.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("%d spans exported, want 2", len(spans))
	}
	for _, s := range spans {
		for _, a := range s.Attributes {
			if strings.Contains(a.Value.String(), "ASSOC-SECRET") {
				t.Errorf("span %q attribute %s carries the id", s.Name, a.Key)
			}
		}
	}
	if strings.Contains(logs.String(), "ASSOC-SECRET") {
		t.Errorf("the logs carry the id: %s", logs.String())
	}
	if lines := logLines(t, logs); len(lines) != 2 || lines[0]["request_id"] == "" {
		t.Errorf("request lines = %v, want two with a request id", lines)
	}
}

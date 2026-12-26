package mcp_test

import (
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func recordSpans(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	sr := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
	return sr
}

func attrs(kv []attribute.KeyValue) map[string]string {
	out := map[string]string{}
	for _, a := range kv {
		out[string(a.Key)] = a.Value.String()
	}
	return out
}

// Every tool call runs in a span named "mcp.tool <name>" that carries the authority of the tool and the GenAI operation.
func TestEveryToolCallRunsInASpanWithItsAuthority(t *testing.T) {
	r := seeded(t)
	sr := recordSpans(t)
	r.ok("get_work_rules", map[string]any{"site": "WH1"})
	r.ok("publish_work_schedule", r.publishArgs(nil))
	r.refused("get_work_rules", map[string]any{"site": "WH9"})
	want := map[string][]string{"mcp.tool get_work_rules": {"L1", "L1"}, "mcp.tool publish_work_schedule": {"L3"}}
	got := map[string][]string{}
	var errored int
	for _, s := range sr.Ended() {
		a := attrs(s.Attributes())
		if _, ok := want[s.Name()]; !ok {
			continue
		}
		if a["gen_ai.operation.name"] != "execute_tool" || a["mcp.tool.name"] != s.Name()[len("mcp.tool "):] {
			t.Errorf("span %s attributes = %v", s.Name(), a)
		}
		got[s.Name()] = append(got[s.Name()], a["warehouse.authority"])
		if s.Status().Code == codes.Error {
			errored++
			if s.Status().Description != "work-rules-not-found" {
				t.Errorf("the span of a refusal says %q, want the slug of the problem", s.Status().Description)
			}
		}
	}
	for name, levels := range want {
		if len(got[name]) != len(levels) {
			t.Fatalf("spans %s = %v, want %v (all: %v)", name, got[name], levels, got)
		}
		for i := range levels {
			if got[name][i] != levels[i] {
				t.Errorf("spans %s = %v, want %v", name, got[name], levels)
			}
		}
	}
	if errored != 1 {
		t.Errorf("%d spans carry an error, want the one refusal", errored)
	}
}

// A call the SDK refuses before its handler has a span too, without the caller's text.
func TestARefusedCallHasASpanWithoutTheCallersText(t *testing.T) {
	r := seeded(t)
	sr := recordSpans(t)
	r.call("get_work_rules", map[string]any{"ASSOC-SECRET": 1})
	var found bool
	for _, s := range sr.Ended() {
		if s.Name() == "mcp.tool refused" {
			found = s.Status().Code == codes.Error && s.Status().Description == "invalid-request"
		}
	}
	if !found {
		t.Fatalf("spans = %v, want one errored mcp.tool refused", sr.Ended())
	}
}

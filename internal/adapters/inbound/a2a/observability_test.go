package a2a_test

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	inbounda2a "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/a2a"
)

func recordSpans(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(tracenoop.NewTracerProvider()) })
	return rec
}

func skillSpans(rec *tracetest.SpanRecorder) []sdktrace.ReadOnlySpan {
	var out []sdktrace.ReadOnlySpan
	for _, s := range rec.Ended() {
		if s.InstrumentationScope().Name == "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/a2a" {
			out = append(out, s)
		}
	}
	return out
}

func attrs(kv []attribute.KeyValue) map[string]string {
	out := map[string]string{}
	for _, a := range kv {
		out[string(a.Key)] = a.Value.String()
	}
	return out
}

// Every skill call runs in a span "a2a.skill <id>" with the authority of the skill and the GenAI operation; an unknown or
// malformed call has a span of a fixed name, because the skill id is the caller's text.
func TestEverySkillCallRunsInASpanThatNamesTheSkillAndItsAuthority(t *testing.T) {
	h := newHarness(t).seed().roster()
	rec := recordSpans(t)
	w := newWire(t, h.deps())
	w.skill(t, "coverage_status", map[string]any{"site": "WH1"})
	w.skill(t, "attendance_status", map[string]any{"site": "WH1"})
	w.skill(t, "coverage_status", map[string]any{"site": "WH1", "from": "2027-02-01", "to": "2027-02-07"})
	w.skill(t, "EMP-1042 publish", nil)
	w.call(t, a2a.NewTextPart("not json"))

	spans := skillSpans(rec)
	var names []string
	for _, s := range spans {
		names = append(names, s.Name())
	}
	want := "[a2a.skill coverage_status a2a.skill attendance_status a2a.skill coverage_status a2a.skill unknown a2a.skill unknown]"
	if fmt.Sprint(names) != want {
		t.Fatalf("span names = %v, want %s", names, want)
	}
	for _, s := range spans[:3] {
		a := attrs(s.Attributes())
		if a["warehouse.authority"] != "L1" || a["gen_ai.operation.name"] != "invoke_agent" || a["gen_ai.agent.name"] != "workforce-scheduling" || a["a2a.skill"] == "" {
			t.Errorf("span %s attributes = %v", s.Name(), a)
		}
	}
	if s := spans[2]; s.Status().Code != codes.Error || s.Status().Description != "work-schedule-not-found" {
		t.Errorf("the span of a refusal says %+v, want the slug of the problem", s.Status())
	}
	for _, s := range spans[3:] {
		if s.Status().Code != codes.Error {
			t.Errorf("the span of a malformed call is %+v", s.Status())
		}
		if a := attrs(s.Attributes()); a["a2a.skill"] != "unknown" {
			t.Errorf("attributes of an unknown skill = %v", a)
		}
	}
}

// ADR 0017: telemetry carries no associate id, no shift id and no database text. Everything a call can put on a span, an event
// or a status is dumped and searched.
func TestNoAssociateIdOrShiftIdReachesTelemetry(t *testing.T) {
	h := newHarness(t).seed().roster()
	offer, away := h.vet(), h.away()
	rec := recordSpans(t)
	w := newWire(t, h.deps())
	for _, args := range []map[string]any{
		{"site": "WH1", "from": periodFrom, "to": periodTo},
		{"flexOfferId": offer},
		{"flexOfferId": "0194f3c2-7b1a-7c3e-8a5d-000000000999"},
	} {
		w.skill(t, "coverage_status", args)
	}
	for _, args := range []map[string]any{
		{"site": "WH1", "associateId": "EMP-1042"},
		{"timeOffId": away},
		{"site": "WH1", "associateId": "EMP-9999"},
		{"site": "WH1", "associateId": "EMP\x01"},
	} {
		w.skill(t, "attendance_status", args)
	}

	var dump strings.Builder
	for _, s := range rec.Ended() {
		fmt.Fprint(&dump, s.Name(), s.Attributes(), s.Status(), s.Events(), s.Links())
	}
	forbidden := append([]string{"EMP-", "EMP\x01", "SHIFT-", offer, away}, shiftIds(h)...)
	for _, bad := range forbidden {
		if strings.Contains(dump.String(), bad) {
			t.Errorf("telemetry carries %q: %s", bad, dump.String())
		}
	}
}

func shiftIds(h *harness) []string {
	var out []string
	for _, id := range h.shifts {
		out = append(out, id)
	}
	return out
}

// The log line of an unexpected failure carries the class and the SQLSTATE of the error, never its text: the text of a database
// error holds the values of the row, and the associate id of this context is personal data.
func TestAnUnexpectedFailureIsLoggedWithoutAssociateIdsOrDatabaseText(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	leak := leakyPgError{}
	w := newWire(t, inbounda2a.Deps{Reads: failingReads{err: fmt.Errorf("list adherence: %w", leak)}})
	w.skill(t, "attendance_status", map[string]any{"site": "WH1", "associateId": "EMP-1042"}).wantProblem(t, 500, "internal-error")

	log := buf.String()
	if log == "" || !strings.Contains(log, "23505") {
		t.Fatalf("the failure was not logged with its SQLSTATE: %q", log)
	}
	for _, bad := range []string{"EMP-1042", "secret-value", "duplicate key"} {
		if strings.Contains(log, bad) {
			t.Errorf("the log carries %q: %s", bad, log)
		}
	}
	if strings.Count(strings.TrimSpace(log), "\n") != 0 {
		t.Errorf("the failure took more than one log line: %s", log)
	}
}

// An unexpected error that is not a database one is logged by its type alone: its text may quote an associate id or a line
// break that forges a log line.
func TestAnUnexpectedErrorOfNoKnownKindIsLoggedByItsTypeOnly(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	w := newWire(t, inbounda2a.Deps{Reads: failingReads{err: errors.New("adherence of EMP-1042 broke\r\nlevel=INFO msg=forged")}})
	w.skill(t, "attendance_status", map[string]any{"site": "WH1"}).wantProblem(t, 500, "internal-error")
	log := buf.String()
	if !strings.Contains(log, "errors.errorString") {
		t.Fatalf("the failure was not logged by its type: %q", log)
	}
	for _, bad := range []string{"EMP-1042", "forged", "broke"} {
		if strings.Contains(log, bad) {
			t.Errorf("the log carries %q: %s", bad, log)
		}
	}
	if strings.Count(strings.TrimSpace(log), "\n") != 0 {
		t.Errorf("the failure took more than one log line: %s", log)
	}
}

type leakyPgError struct{}

func (leakyPgError) Error() string    { return "duplicate key: (associate_id)=(EMP-1042) secret-value" }
func (leakyPgError) SQLState() string { return "23505" }

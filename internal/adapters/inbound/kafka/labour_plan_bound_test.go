package kafka

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// bigPoison is a valid CloudEvent whose data has a wrongly typed field and 600 KB of padding: the decoder's own error
// quotes the whole data, which is the input that used to make the dead letter larger than the broker accepts.
func bigPoison(t *testing.T) []byte {
	t.Helper()
	e := withData(example(t, "LabourPlanCommitted", "namesAScheduledShift"), map[string]any{"planned_heads": "x", "padding": strings.Repeat("p", 600_000)})
	return messageOf(t, e).Value
}

func headerOf(t *testing.T, headers []headerKV, key string) string {
	t.Helper()
	for _, h := range headers {
		if h.Key == key {
			return h.Value
		}
	}
	t.Fatalf("no header %s", key)
	return ""
}

type headerKV struct{ Key, Value string }

// A poison message of 600 KB is dead-lettered with a cause of at most 512 bytes plus its marker: the headers the
// consumer adds stay under 4 KB, the raw value is untouched and the offset is committed past, so one big message never
// makes the dead letter too large to write.
func TestABigPoisonMessageIsDeadLetteredWithABoundedCause(t *testing.T) {
	h := newHarness(t)
	raw := bigPoison(t)
	msg := messageOf(t, example(t, "LabourPlanCommitted", "namesAScheduledShift"))
	msg.Value = raw
	h.mustRun(t, msg)
	if len(h.dlq.written) != 1 || len(h.reader.committed) != 1 {
		t.Fatalf("dead letters %d, commits %d: the message must be dead-lettered once and committed past", len(h.dlq.written), len(h.reader.committed))
	}
	got := h.dlq.written[0]
	if string(got.Value) != string(raw) {
		t.Fatal("the dead letter must carry the raw value")
	}
	added := 0
	var hs []headerKV
	for _, hd := range got.Headers {
		added += len(hd.Key) + len(hd.Value)
		hs = append(hs, headerKV{hd.Key, string(hd.Value)})
	}
	if added >= 4096 {
		t.Fatalf("the headers of the dead letter are %d bytes, want under 4 KB", added)
	}
	cause := headerOf(t, hs, "x-dlq-error")
	if len(cause) > MaxCauseBytes+len(CauseMarker) || !strings.Contains(cause, "decode data") || !utf8.ValidString(cause) {
		t.Fatalf("cause = %d bytes (valid UTF-8 %v), want at most %d and saying what failed: %.200s", len(cause), utf8.ValidString(cause), MaxCauseBytes+len(CauseMarker), cause)
	}
}

// The same bounded text reaches the log line and the span: none of them quotes the payload.
func TestTheBoundedCauseIsWhatTheLogAndTheSpanCarry(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(prev); _ = provider.Shutdown(t.Context()) })
	rec := newCRLFRecorder()
	h := newHarness(t)
	h.consumer.logger = slog.New(rec)
	msg := messageOf(t, example(t, "LabourPlanCommitted", "namesAScheduledShift"))
	msg.Value = bigPoison(t)
	h.mustRun(t, msg)
	reasons := rec.values("reason")
	if len(reasons) != 1 || len(reasons[0]) > MaxCauseBytes+len(CauseMarker) {
		t.Fatalf("log reasons = %d of the lengths %v, want one of at most %d bytes", len(reasons), lengths(reasons), MaxCauseBytes+len(CauseMarker))
	}
	// changed because: the dead-letter write now has a producer span beside the consume span.
	var spans tracetest.SpanStubs
	for _, s := range exporter.GetSpans() {
		if s.SpanKind == trace.SpanKindConsumer {
			spans = append(spans, s)
		}
	}
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want one", len(spans))
	}
	if n := len(spans[0].Status.Description); n == 0 || n > MaxCauseBytes+len(CauseMarker) {
		t.Fatalf("the span status is %d bytes, want the bounded cause", n)
	}
	for _, ev := range spans[0].Events {
		for _, a := range ev.Attributes {
			if len(a.Value.String()) > 2*(MaxCauseBytes+len(CauseMarker)) {
				t.Fatalf("the span event %s carries %d bytes", a.Key, len(a.Value.String()))
			}
		}
	}
}

func lengths(s []string) []int {
	out := make([]int, len(s))
	for i, v := range s {
		out[i] = len(v)
	}
	return out
}

// BoundCause keeps the start of the cause, cuts on a rune boundary, strips what could forge a log line and says it cut.
func TestBoundCause(t *testing.T) {
	if got := BoundCause(nil); got != "" {
		t.Fatalf("no error has no text: %q", got)
	}
	short := errors.New("planned_heads must not be negative")
	if got := BoundCause(short); got != short.Error() {
		t.Fatalf("a short cause is kept: %q", got)
	}
	exact := errors.New(strings.Repeat("a", MaxCauseBytes))
	if got := BoundCause(exact); got != exact.Error() {
		t.Fatalf("a cause of exactly the bound is kept whole: %d bytes", len(got))
	}
	over := errors.New(strings.Repeat("a", MaxCauseBytes+1))
	if got := BoundCause(over); len(got) != MaxCauseBytes+len(CauseMarker) || !strings.HasSuffix(got, CauseMarker) || !strings.HasPrefix(got, strings.Repeat("a", MaxCauseBytes)) {
		t.Fatalf("a cause one byte over is cut at the bound and marked: %d bytes", len(got))
	}
	wide := errors.New(strings.Repeat("a", MaxCauseBytes-1) + "é" + "tail") // the two-byte rune straddles the bound
	if got := BoundCause(wide); !utf8.ValidString(got) || len(got) > MaxCauseBytes+len(CauseMarker) || !strings.HasPrefix(got, strings.Repeat("a", MaxCauseBytes-1)) {
		t.Fatalf("a rune cut in half: %q", got[len(got)-20:])
	}
	if got := BoundCause(errors.New("a\xffb")); !utf8.ValidString(got) {
		t.Fatalf("invalid UTF-8 survived: %q", got)
	}
	if got := BoundCause(errors.New("one\r\ntwo\nthree")); strings.ContainsAny(got, "\r\n") {
		t.Fatalf("a line break survived: %q", got)
	}
}

// A transient failure whose text is huge is logged bounded too, on every attempt.
func TestARetriedFailureIsLoggedBounded(t *testing.T) {
	rec := newCRLFRecorder()
	h := newHarness(t)
	h.build(t, &brokenApplier{real: h.applier, err: errors.New(strings.Repeat("e", 100_000)), failures: 2})
	h.consumer.logger = slog.New(rec)
	h.mustRun(t, plan(t, 1))
	got := rec.values("error")
	if len(got) != 2 {
		t.Fatalf("logged %d attempts, want 2", len(got))
	}
	for _, v := range got {
		if len(v) > MaxCauseBytes+len(CauseMarker) {
			t.Fatalf("a retry logged %d bytes", len(v))
		}
	}
}

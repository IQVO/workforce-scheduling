//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	nooptrace "go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// A query has a span, and neither its parameters nor the values a database error quotes are on it.
func TestQuerySpansCarryNoValues(t *testing.T) {
	sr := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(nooptrace.NewTracerProvider()) })
	// The pool takes its tracer from the global provider when it is made, so it is made after the provider is set: a run that
	// follows another in the same process (-count=2) has put the no-op provider back, and a pool made before would trace nothing.
	pool := pgtest.NewPool(t)
	ctx, root := provider.Tracer("test").Start(context.Background(), "root")
	var n int
	if err := pool.QueryRow(ctx, "SELECT CAST($1::text AS int)", "ASSOC-SECRET").Scan(&n); err == nil {
		t.Fatal("want a cast error")
	}
	root.End()
	var errored bool
	for _, s := range sr.Ended() {
		if s.InstrumentationScope().Name != "github.com/exaring/otelpgx" {
			continue
		}
		if text := fmt.Sprint(s.Name(), s.Attributes(), s.Events(), s.Status()); strings.Contains(text, "ASSOC-SECRET") {
			t.Errorf("the span carries the value: %s", text)
		}
		errored = errored || s.Status().Code == codes.Error
	}
	if !errored {
		t.Errorf("no errored database span among %d", len(sr.Ended()))
	}
}

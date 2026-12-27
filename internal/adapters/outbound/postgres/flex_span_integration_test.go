//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	nooptrace "go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// The statements of the flex offers (open, accept, read, list, close, the lock of the offers of a change) put no value on a span:
// neither the associate who took a head nor an id, and no text a database error quotes (ADR 0017).
func TestTheFlexStatementsPutNoValueOnADatabaseSpan(t *testing.T) {
	sr := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(nooptrace.NewTracerProvider()) })
	w := newFlexRacer(t) // the pool is made after the provider is set
	ctx, root := provider.Tracer("test").Start(context.Background(), "root")
	_, shift := w.world(t)
	const who = "SPAN-SECRET-ASSOCIATE"
	w.qualified(t, who)
	id, err := w.offer(shift, "VET", 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.flex.AcceptFlexOffer(ctx, id, who); err != nil {
		t.Fatal(err)
	}
	if _, err := w.flex.AcceptFlexOffer(ctx, id, who); err != nil { // a replay
		t.Fatal(err)
	}
	if _, err := w.flex.GetFlexOffer(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := w.flex.ListFlexOffers(ctx, usecases.FlexQuery{Site: "WH1", ScheduledShiftId: shift}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.flex.CloseFlexOffer(ctx, id); err != nil {
		t.Fatal(err)
	}
	root.End()
	seen := 0
	for _, s := range sr.Ended() {
		if s.InstrumentationScope().Name != "github.com/exaring/otelpgx" {
			continue
		}
		text := fmt.Sprint(s.Name(), s.Attributes(), s.Events(), s.Status())
		seen++
		for _, secret := range []string{who, shift, id} {
			if strings.Contains(text, secret) {
				t.Errorf("a span carries %q: %s", secret, text)
			}
		}
	}
	if seen < 10 {
		t.Fatalf("%d database spans among %d: the test looks at nothing", seen, len(sr.Ended()))
	}
}

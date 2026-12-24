package telemetry_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
)

// The labour plan consumer reports one counter per outcome and the instant the copy last changed; both are exposed
// from the first scrape, so a flat line means a silent consumer and not a missing series.
func TestTheLabourPlanConsumerIsCountedByOutcome(t *testing.T) {
	m, err := telemetry.NewMetrics()
	if err != nil {
		t.Fatal(err)
	}
	if got := scrape(t, m); !strings.Contains(got, "workforce_scheduling_labour_plan_last_applied_timestamp_seconds 0\n") {
		t.Fatalf("the last-applied gauge is not exposed at zero:\n%.600s", got)
	}
	ctx := context.Background()
	for _, outcome := range []string{"applied", "applied", "stale", "poison"} {
		m.MessageHandled(ctx, outcome)
	}
	m.Applied(ctx, time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC))
	got := scrape(t, m)
	for _, want := range []string{
		`workforce_scheduling_labour_plan_messages_total{outcome="applied"} 2`,
		`workforce_scheduling_labour_plan_messages_total{outcome="stale"} 1`,
		`workforce_scheduling_labour_plan_messages_total{outcome="poison"} 1`,
		"workforce_scheduling_labour_plan_last_applied_timestamp_seconds 1.7978436e+09",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

// A label the consumer made up is folded into one value, so a bug cannot grow the series without bound.
func TestAnUnknownOutcomeIsFoldedIntoOne(t *testing.T) {
	m, _ := telemetry.NewMetrics()
	m.MessageHandled(context.Background(), "whatever-a-bug-says")
	if got := scrape(t, m); !strings.Contains(got, `workforce_scheduling_labour_plan_messages_total{outcome="other"} 1`) {
		t.Fatalf("an unknown outcome was not folded:\n%s", got)
	}
}

// The counter of a consumer that ended on its own is exposed at zero from the first scrape and moves by one per stop.
func TestAConsumerThatStoppedIsCounted(t *testing.T) {
	m, err := telemetry.NewMetrics()
	if err != nil {
		t.Fatal(err)
	}
	const series = "workforce_scheduling_labour_plan_consumer_stopped_total"
	if got := scrape(t, m); !strings.Contains(got, series+" 0\n") {
		t.Fatalf("the stop counter is not exposed at zero:\n%.400s", got)
	}
	m.ConsumerStopped()
	if got := scrape(t, m); !strings.Contains(got, series+" 1\n") {
		t.Fatalf("the stop was not counted:\n%s", got)
	}
}

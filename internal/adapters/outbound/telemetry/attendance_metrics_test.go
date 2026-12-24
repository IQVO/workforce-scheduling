package telemetry_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
)

// The attendance consumer and the sweeper report series of their own, exposed from the first scrape, so a flat line
// means a silent consumer and not a missing series; the labour plan series do not move with them.
func TestTheAttendanceConsumerAndTheSweeperAreCounted(t *testing.T) {
	m, err := telemetry.NewMetrics()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"workforce_scheduling_attendance_last_applied_timestamp_seconds 0\n", "workforce_scheduling_attendance_consumer_stopped_total 0\n",
		"workforce_scheduling_adherence_sweep_passes_total 0\n", `workforce_scheduling_attendance_messages_total{outcome="unmatched"} 0`,
	} {
		if got := scrape(t, m); !strings.Contains(got, want) {
			t.Fatalf("%q is not exposed at zero:\n%.800s", want, got)
		}
	}
	obs := m.Attendance()
	ctx := context.Background()
	for _, outcome := range []string{"applied", "unmatched", "unmatched", "duplicate", "poison", "clamped", "made-up"} {
		obs.MessageHandled(ctx, outcome)
	}
	obs.Applied(ctx, time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC))
	obs.ConsumerStopped()
	obs.SweepPass(3)
	obs.SweepPass(0)
	got := scrape(t, m)
	for _, want := range []string{
		`workforce_scheduling_attendance_messages_total{outcome="applied"} 1`, `workforce_scheduling_attendance_messages_total{outcome="unmatched"} 2`,
		`workforce_scheduling_attendance_messages_total{outcome="duplicate"} 1`, `workforce_scheduling_attendance_messages_total{outcome="clamped"} 1`, `workforce_scheduling_attendance_messages_total{outcome="poison"} 1`,
		`workforce_scheduling_attendance_messages_total{outcome="other"} 1`, "workforce_scheduling_attendance_last_applied_timestamp_seconds 1.7978436e+09",
		"workforce_scheduling_attendance_consumer_stopped_total 1\n", "workforce_scheduling_adherence_sweep_passes_total 2\n", "workforce_scheduling_adherence_swept_rows_total 3\n",
		`workforce_scheduling_labour_plan_messages_total{outcome="applied"} 0`, "workforce_scheduling_labour_plan_consumer_stopped_total 0\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

package telemetry_test

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

func TestScheduleCountersCountByOutcomeAndReason(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(noopmetric.NewMeterProvider()) })
	c := telemetry.NewScheduleCounters()
	c.AssociateAssigned(context.Background(), ports.ErrNotFound)
	c.SchedulePublished(context.Background(), nil)
	c.SchedulePublished(context.Background(), schedule.ErrAlreadyPublished)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
				outcome, _ := p.Attributes.Value("outcome")
				reason, _ := p.Attributes.Value("reason")
				got[m.Name+" "+outcome.AsString()+" "+reason.AsString()] = p.Value
			}
		}
	}
	for _, want := range []string{
		"workforce_scheduling.associate.assigned failed not-found",
		"workforce_scheduling.schedule.published succeeded none",
		"workforce_scheduling.schedule.published failed already-published",
	} {
		if got[want] != 1 {
			t.Errorf("%s = %d, want 1 (all: %v)", want, got[want], got)
		}
	}
}

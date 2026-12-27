package telemetry_test

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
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

func TestProposalCountersCountByOutcomeAndReasonAndCarryNoId(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(noopmetric.NewMeterProvider()) })
	c := telemetry.NewProposalCounters()
	ctx := context.Background()
	c.ScheduleProposed(ctx, repository.ProposalOutcome{Proposed: 3, Unfilled: 1}, nil)
	c.ScheduleProposed(ctx, repository.ProposalOutcome{Proposed: 2, Truncated: true}, nil)
	c.ScheduleProposed(ctx, repository.ProposalOutcome{}, ports.ErrNotFound)
	c.ScheduleProposed(ctx, repository.ProposalOutcome{Unclassified: true}, errors.New("a refusal nobody taught"))
	c.ScheduleProposed(ctx, repository.ProposalOutcome{}, errors.New("boom"))
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
				outcome, _ := p.Attributes.Value("outcome")
				reason, _ := p.Attributes.Value("reason")
				if p.Attributes.Len() > 2 {
					t.Errorf("%s carries %d labels", m.Name, p.Attributes.Len())
				}
				got[m.Name+" "+outcome.AsString()+" "+reason.AsString()] = p.Value
			}
		}
	}
	for want, n := range map[string]int64{
		"workforce_scheduling.schedule.proposals succeeded none":      1,
		"workforce_scheduling.schedule.proposals succeeded truncated": 1,
		"workforce_scheduling.schedule.proposals failed not-found":    1,
		"workforce_scheduling.schedule.proposals failed unclassified": 1,
		"workforce_scheduling.schedule.proposals failed other":        1,
		"workforce_scheduling.schedule.proposed_assignments  ":        5,
		"workforce_scheduling.schedule.unfilled_gaps  ":               1,
	} {
		if got[want] != n {
			t.Errorf("%q = %d, want %d (all: %v)", want, got[want], n, got)
		}
	}
}

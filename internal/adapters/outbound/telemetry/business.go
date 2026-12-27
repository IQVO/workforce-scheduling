package telemetry

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// ScheduleCounters counts the assignments and publications of work schedules by outcome and reason. No label carries
// an id: every value is one of a fixed set.
type ScheduleCounters struct{ assigned, published metric.Int64Counter }

var _ ports.ScheduleObserver = ScheduleCounters{}

// NewScheduleCounters builds the counters on the global MeterProvider.
func NewScheduleCounters() ScheduleCounters {
	meter := otel.Meter("github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry")
	// An instrument that cannot be built is a no-op one; the error is reported to the SDK's handler.
	assigned, err := meter.Int64Counter("workforce_scheduling.associate.assigned")
	if err != nil {
		otel.Handle(err)
	}
	published, err := meter.Int64Counter("workforce_scheduling.schedule.published")
	if err != nil {
		otel.Handle(err)
	}
	return ScheduleCounters{assigned: assigned, published: published}
}

// AssociateAssigned implements ports.ScheduleObserver.
func (c ScheduleCounters) AssociateAssigned(ctx context.Context, err error) {
	count(ctx, c.assigned, err)
}

// SchedulePublished implements ports.ScheduleObserver.
func (c ScheduleCounters) SchedulePublished(ctx context.Context, err error) {
	count(ctx, c.published, err)
}

func count(ctx context.Context, counter metric.Int64Counter, err error) {
	outcome, reason := "succeeded", "none"
	if err != nil {
		outcome, reason = "failed", "other"
		if _, ok := schedule.AsNotPublishable(err); ok {
			reason = "not-publishable"
		} else if errors.Is(err, schedule.ErrAlreadyPublished) {
			reason = "already-published"
		} else if errors.Is(err, ports.ErrNotFound) {
			reason = "not-found"
		}
	}
	counter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome), attribute.String("reason", reason)))
}

// ProposalCounters counts the schedule proposals by outcome and the assignments they proposed and left unfilled, in numbers
// only. No label carries an id: every value is one of a fixed set.
type ProposalCounters struct{ proposals, proposed, unfilled metric.Int64Counter }

var _ ports.ProposalObserver = ProposalCounters{}

// NewProposalCounters builds the counters on the global MeterProvider.
func NewProposalCounters() ProposalCounters {
	meter := otel.Meter("github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry")
	build := func(name string) metric.Int64Counter {
		c, err := meter.Int64Counter(name)
		if err != nil {
			otel.Handle(err) // an instrument that cannot be built is a no-op one
		}
		return c
	}
	return ProposalCounters{
		proposals: build("workforce_scheduling.schedule.proposals"), proposed: build("workforce_scheduling.schedule.proposed_assignments"),
		unfilled: build("workforce_scheduling.schedule.unfilled_gaps"),
	}
}

// ScheduleProposed implements ports.ProposalObserver.
func (c ProposalCounters) ScheduleProposed(ctx context.Context, outcome repository.ProposalOutcome, err error) {
	result, reason := "succeeded", "none"
	switch {
	case err != nil:
		result, reason = "failed", "other"
		if errors.Is(err, ports.ErrNotFound) {
			reason = "not-found"
		}
		if outcome.Unclassified { // the roster refused a candidate for a reason a proposal was not taught: a defect, counted
			reason = "unclassified"
		}
	case outcome.Truncated:
		reason = "truncated"
	}
	c.proposals.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", result), attribute.String("reason", reason)))
	if err == nil {
		c.proposed.Add(ctx, int64(outcome.Proposed))
		c.unfilled.Add(ctx, int64(outcome.Unfilled))
	}
}

// FlexCounters counts the transitions of the flex offers by event, kind and close reason. No label carries an id: every value is
// one of a fixed set (the three event names, VET and VTO, the close reason codes and "none").
type FlexCounters struct{ transitions metric.Int64Counter }

var _ ports.FlexObserver = FlexCounters{}

// NewFlexCounters builds the counter on the global MeterProvider.
func NewFlexCounters() FlexCounters {
	meter := otel.Meter("github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry")
	transitions, err := meter.Int64Counter("workforce_scheduling.flex_offer.transitions")
	if err != nil {
		otel.Handle(err)
	}
	return FlexCounters{transitions: transitions}
}

// OfferTransitioned implements ports.FlexObserver.
func (c FlexCounters) OfferTransitioned(ctx context.Context, event, kind, reason string) {
	c.transitions.Add(ctx, 1, metric.WithAttributes(attribute.String("event", event), attribute.String("kind", kind), attribute.String("reason", reason)))
}

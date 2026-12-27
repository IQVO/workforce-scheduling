package usecases

import (
	"context"
	"errors"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// LabourPlanConsumer names the claims of the labour plan consumer in the table of consumed event ids.
const LabourPlanConsumer = "labour-plan"

// The outcomes of a consumed message. They are a closed set so the counter that carries them stays low-cardinality.
const (
	// OutcomeApplied: the copy changed and names a scheduled shift, so the coverage was recomputed.
	OutcomeApplied = "applied"
	// OutcomeUnmatched: the copy changed but the plan names no scheduled shift (a legacy plan), so it feeds no coverage.
	OutcomeUnmatched = "unmatched"
	// OutcomeDuplicate: the CloudEvents id was already processed.
	OutcomeDuplicate = "duplicate"
	// OutcomeStale: the version was equal to or lower than the one held.
	OutcomeStale = "stale"
	// OutcomeUnknown: a type this consumer does not act on, committed past. Set by the consumer.
	OutcomeUnknown = "unknown"
	// OutcomePoison: the message broke the published contract and went to the dead-letter topic. Set by the consumer.
	OutcomePoison = "poison"
	// OutcomeRetried: applying the message failed for a reason that is not the message's fault and will be tried
	// again; one count per failed attempt. Set by the consumer.
	OutcomeRetried = "retried"
)

// RecordLabourRequirement applies one LabourPlanCommitted of warehouse-planning to the local copy and to the
// coverage it feeds. The claim on the CloudEvents id, the version-guarded save, the recompute of the coverage rows
// and the events it raises all run in ONE unit of work: a failure rolls every one of them back, so the redelivered
// message is applied again, and a committed claim makes every redelivery a no-op.
type RecordLabourRequirement struct {
	Requirements ports.RequirementCopy
	Consumed     ports.ConsumedEvents
	Coverage     ports.CoverageProjector
	UoW          ports.UnitOfWork
	Clock        ports.Clock
	Events       ports.EventSink
	// Flex closes the open flex offers the new plan leaves without a gap or a surplus, in the same unit of work (ADR 0019).
	// It is optional so that a consumer without flex offers stays what it was; the composition sets it.
	Flex *FlexCloser
}

// Execute validates r, claims eventId and stores r when it supersedes the stored plan. A requirement that breaks the
// contract returns an error wrapping coverage.ErrInvalidRequirement before anything is claimed.
func (uc *RecordLabourRequirement) Execute(ctx context.Context, eventId string, r coverage.Requirement) (outcome string, err error) {
	r = r.Normalised()
	if err := r.Validate(); err != nil {
		return "", err
	}
	if eventId == "" {
		return "", errors.New("usecases: a consumed event needs its CloudEvents id")
	}
	now := uc.Clock.Now()
	err = uc.UoW.Do(ctx, func(ctx context.Context) error {
		outcome, err = uc.apply(ctx, eventId, r, now)
		return err
	})
	if err != nil {
		return "", err
	}
	return outcome, nil
}

func (uc *RecordLabourRequirement) apply(ctx context.Context, eventId string, r coverage.Requirement, now time.Time) (string, error) {
	isNew, err := uc.Consumed.Claim(ctx, LabourPlanConsumer, eventId)
	if err != nil {
		return "", err
	}
	if !isNew {
		return OutcomeDuplicate, nil
	}
	stored, found, err := uc.Requirements.GetForUpdate(ctx, r.Key)
	if err != nil {
		return "", err
	}
	if !r.Supersedes(stored.Version, found) {
		return OutcomeStale, nil
	}
	changed, err := uc.Requirements.Save(ctx, r, now)
	if err != nil {
		return "", err
	}
	if !changed {
		return OutcomeStale, nil // the store's own guard refused it: another writer committed a higher version first
	}
	targets := requirementTargets(stored, found, r)
	if err := refreshAndAppend(ctx, uc.Coverage, uc.Events, targets, now); err != nil {
		return "", err
	}
	if err := uc.closeOffers(ctx, now, targets); err != nil {
		return "", err
	}
	if !r.Matched() {
		return OutcomeUnmatched, nil
	}
	return OutcomeApplied, nil
}

// requirementTargets are the coverage rows a stored plan moves: the row it feeds now and, when it named another
// scheduled shift before, the row it leaves.
func requirementTargets(stored coverage.Requirement, found bool, r coverage.Requirement) []coverage.Target {
	var out []coverage.Target
	if k, ok := r.CoverageKey(); ok {
		out = append(out, coverage.Target{Key: k, Site: r.Key.Site})
	}
	if !found {
		return out
	}
	if k, ok := stored.CoverageKey(); ok {
		out = append(out, coverage.Target{Key: k, Site: stored.Key.Site})
	}
	return out
}

// refreshAndAppend recomputes the rows of the targets and puts the events of the rows that are news (an evaluation, a gap)
// on the outbox, in the order of their keys, inside the caller's unit of work.
func refreshAndAppend(ctx context.Context, projector ports.CoverageProjector, sink ports.EventSink, targets []coverage.Target, at time.Time) error {
	if len(targets) == 0 {
		return nil
	}
	evs, err := projector.Refresh(ctx, coverage.Normalise(targets), at)
	if err != nil || len(evs) == 0 {
		return err
	}
	out := make([]calendar.Event, 0, len(evs))
	for _, e := range evs {
		out = append(out, e)
	}
	return sink.Append(ctx, out...)
}

// closeOffers closes the open flex offers of the rows the plan moved that the new heads no longer support, after the coverage
// rows are recomputed: the last rank of the lock order (ADR 0019).
func (uc *RecordLabourRequirement) closeOffers(ctx context.Context, now time.Time, targets []coverage.Target) error {
	if uc.Flex == nil {
		return nil
	}
	keys := make([]flex.Key, 0, len(targets))
	for _, t := range targets {
		keys = append(keys, flex.Key{Shift: t.Key.Shift, Path: t.Key.Path})
	}
	return uc.Flex.AfterCoverage(ctx, now, keys)
}

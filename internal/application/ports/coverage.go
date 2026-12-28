package ports

import (
	"context"
	"errors"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
)

// ErrStoreRejected marks a write the store refused because of the data itself (a value out of range, a CHECK or
// another constraint): no retry can fix it, so a consumer sends the message to its dead-letter topic. Any other
// failure of the store (it is down, slow or failing over) is the environment's and is retried.
var ErrStoreRejected = errors.New("ports: the store rejected the data")

// CoverageProjector recomputes the coverage rows of a set of (scheduled shift, path) keys inside the unit of work
// of the change that made them stale: a roster that published, or was amended, or a plan that arrived.
type CoverageProjector interface {
	// Refresh recomputes, in one set, the rows of the targets (a row that is missing is created, with the site of
	// its target) from what the store holds at that moment: the heads of the published and of the draft schedules
	// whose assignments name the path, the plan that names the key and the site of the shift. It locks the rows in
	// the byte order of their keys, so two writers never wait for each other in a circle, and returns, in the order
	// of the keys, the events of the rows that are news: for each row its CoverageEvaluated when the heads it requires or
	// the heads scheduled on its path changed (the first computation of a key included, a covered key included), then its
	// CoverageGapDetected when its gap is news (coverage.ShouldRaise). A recompute that changes neither returns nothing.
	// It appends none: the caller puts them on the outbox in the same unit of work.
	Refresh(ctx context.Context, targets []coverage.Target, at time.Time) ([]coverage.Event, error)
}

// RequirementCopy keeps the local copy of warehouse-planning's labour plans, one per (site, shift id, path).
type RequirementCopy interface {
	// GetForUpdate returns the stored requirement of the plan key and holds the key until the unit of work ends, so
	// two consumers of one plan take turns; found is false when none is stored. A plan that was stored without a
	// scheduled shift is returned with an empty one.
	GetForUpdate(ctx context.Context, key coverage.PlanKey) (coverage.Requirement, bool, error)
	// Save stores the requirement over the one held, only when its version is higher (the store's own guard, so an
	// equal or lower one is never written even if two writers raced past the caller's check); changed is false when
	// the guard refused it. A refusal by the data itself wraps ErrStoreRejected.
	Save(ctx context.Context, r coverage.Requirement, receivedAt time.Time) (changed bool, err error)
}

// ConsumedEvents is the claim of a consumer on a CloudEvents id: the second claim of one id is refused. It joins the
// unit of work carried in ctx, so a rolled-back apply releases its claim and the redelivery is applied again.
type ConsumedEvents interface {
	// Claim records the id for the consumer and returns true when this call recorded it, false when it was there.
	Claim(ctx context.Context, consumer, eventId string) (bool, error)
}

// CoverageReader serves the coverage read model and the plans that feed none.
type CoverageReader interface {
	// Get returns the row with the cancelled flag of its shift, or ErrNotFound.
	Get(ctx context.Context, key coverage.Key) (repository.CoverageEntry, error)
	// List returns at most f.Limit rows matching the filter in the byte order of (site, scheduled shift id, path),
	// strictly after f.After. A gap of GapOpen leaves out the rows of cancelled shifts: a cancelled shift's gap is not
	// actionable (the other filters keep them, flagged). A filter it cannot serve is repository.ErrInvalidCoverageFilter.
	List(ctx context.Context, f repository.CoverageFilter) ([]repository.CoverageEntry, error)
	// Unmatched returns at most f.Limit stored plans that name no scheduled shift, in the byte order of their key
	// (site, shift id, path), strictly after f.After.
	Unmatched(ctx context.Context, f repository.UnmatchedFilter) ([]coverage.Requirement, error)
	// CountUnmatched counts every stored plan that names no scheduled shift.
	CountUnmatched(ctx context.Context) (int, error)
}

// ConsumerObserver is told what became of every message a consumer handled. outcome is one of a small closed set
// (the usecases.Outcome constants) so the counter that carries it stays low-cardinality.
type ConsumerObserver interface {
	// MessageHandled counts one message that reached its outcome (or one failed attempt, outcome "retried").
	MessageHandled(ctx context.Context, outcome string)
	// Applied stamps the instant the copy last changed.
	Applied(ctx context.Context, at time.Time)
}

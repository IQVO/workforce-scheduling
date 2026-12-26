package ports

import (
	"context"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// FlexOfferRepo persists FlexOffer aggregates by id with their acceptances. Inside a UnitOfWork it joins the transaction
// carried in ctx.
//
// Lock order (ADR 0019): the rows of the offers are the LAST rank, after the schedule row, the locks of the associates, the
// decisions lock, the coverage rows and the adherence rows (ADR 0018). A transaction that holds an offer row takes no other
// lock of a lower rank, and the offers of a set are always taken in one statement in the byte order of their keys.
type FlexOfferRepo interface {
	// Save inserts the offer when expectedVersion is 0 (an id that is stored is flex.ErrConcurrentUpdate; a second OPEN offer
	// of the scheduled shift and path is flex.ErrOpenOfferExists), else updates it only when the stored version is
	// expectedVersion, the version the caller read when it loaded the offer; another stored version, or no stored offer, is
	// flex.ErrConcurrentUpdate. The acceptances the offer holds beyond the stored ones are written in the same call; one
	// associate never holds two heads of one offer. Pending events are not saved, and the instants are stored as given: an
	// adapter keeps at least microseconds.
	Save(ctx context.Context, o *flex.Offer, expectedVersion int64) error
	// Get returns the offer with its acceptances, or ErrNotFound. It is a plain read: it takes no lock.
	Get(ctx context.Context, id flex.Id) (*flex.Offer, error)
	// GetForUpdate is Get with the row of the offer locked until the unit of work ends.
	GetForUpdate(ctx context.Context, id flex.Id) (*flex.Offer, error)
	// List returns at most f.Limit offers matching the filter, without their acceptances, ordered by site, scheduled shift,
	// path and id in byte order, strictly after f.After. A filter it cannot serve is repository.ErrInvalidFlexFilter.
	List(ctx context.Context, f repository.FlexFilter) ([]repository.FlexSummary, error)
	// LockOpen returns the OPEN offers of the keys, with their acceptances, and holds their rows until the unit of work
	// ends, in ONE statement in the byte order of (scheduled shift, path, id): two callers never wait for each other in a
	// circle. A key that holds none adds none.
	LockOpen(ctx context.Context, keys []flex.Key) ([]*flex.Offer, error)
	// LockOpenOfShift is LockOpen for every path of one scheduled shift.
	LockOpenOfShift(ctx context.Context, shift shared.ScheduledShiftId) ([]*flex.Offer, error)
	// ShareCoverage reads the coverage row of the key, holds it in SHARE mode until the unit of work ends (a recompute of
	// the row waits for the unit that opens an offer on it, and the other way round) and returns what an offer is judged by.
	// A row that is not stored is a Coverage that is not Known.
	ShareCoverage(ctx context.Context, key flex.Key) (flex.Coverage, error)
	// Coverage reads the coverage rows of the keys without a lock; a key with no row is not Known. It is what the rows read
	// as in the unit of work that recomputed them.
	Coverage(ctx context.Context, keys []flex.Key) (map[flex.Key]flex.Coverage, error)
}

// FlexOfferIds mints the ids of flex offers. Only this context mints them.
type FlexOfferIds interface {
	NewFlexOfferId() flex.Id
}

// FlexSchedules finds the roster a shift belongs to and reads the shift an offer is about.
type FlexSchedules interface {
	// ShareShift reads the scheduled shift and holds its row in SHARE mode until the unit of work ends: a cancellation or a
	// reschedule of the shift (which holds the row exclusively) waits for the unit that has read it, and the other way round, so
	// an offer is judged by the shift as the calendar left it and is seen by the next change of the shift. found is false when no
	// shift has the id.
	ShareShift(ctx context.Context, id shared.ScheduledShiftId) (fact schedule.ShiftFact, found bool, err error)
	// ScheduleCovering returns the key of the schedule of the site whose period holds the day; found is false when none does.
	ScheduleCovering(ctx context.Context, site shared.SiteCode, day shared.LocalDate) (key schedule.ScheduleKey, found bool, err error)
}

// FlexObserver is told what became of every transition of an offer. Every value is one of a small closed set (the event
// name, the kind and the close reason code), so no label carries an id.
type FlexObserver interface {
	OfferTransitioned(ctx context.Context, event string, kind string, reason string)
}

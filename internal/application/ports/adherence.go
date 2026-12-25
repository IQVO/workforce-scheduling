package ports

import (
	"context"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// AdherenceStore reads the facts a recompute of the adherence needs, holds the rows it will write, and writes them.
// Every call joins the unit of work carried in ctx: a rolled-back unit leaves no row behind.
type AdherenceStore interface {
	// LoadSchedule returns the scope of a PUBLISHED schedule: its assignments with the window of each shift and
	// whether the calendar cancelled it, the rows stored for the schedule (the ones of assignments that are gone
	// too) and the attendance facts of the site for the associates concerned, from StartLead before the first
	// window to MaxPairSpan after the last. It locks the stored rows until the unit of work ends, in the byte order of
	// their keys. A schedule that is a draft or not stored is an empty scope.
	LoadSchedule(ctx context.Context, key schedule.ScheduleKey) (adherence.Scope, error)
	// LoadAssociate returns the scope of one associate at one site around the instant at: the windows and the facts
	// within adherence.Horizon of it, and the stored rows of those windows. It first takes the schedules the windows
	// belong to under a shared lock (so a publication in flight finishes first) and then the rows under an exclusive
	// one, in the byte order of their keys. An associate with no published assignment there is an empty scope.
	LoadAssociate(ctx context.Context, site shared.SiteCode, who shared.AssociateId, at time.Time) (adherence.Scope, error)
	// Save writes the rows: a row that is not stored is inserted, one that is stored is replaced, guarded by the
	// version it was loaded with (the rows are held, so the guard only ever refuses a bug). A refusal by the data
	// itself wraps ErrStoreRejected.
	Save(ctx context.Context, rows []adherence.Row) error
	// ClaimDue claims at most one row that is pending and whose window started at least noShowAfter before now, the
	// earliest first, with the flag of its shift (the calendar may have cancelled it, which the judgement turns into a
	// cancelled row). The row is locked until the unit of work ends and a row another transaction holds is skipped, so
	// two claimers never take one row. found is false when none is due.
	ClaimDue(ctx context.Context, now time.Time, noShowAfter time.Duration) (entry repository.AdherenceEntry, found bool, err error)
}

// AttendanceCopy keeps the local copy of workforce-management's attendance facts, one per CloudEvents id.
type AttendanceCopy interface {
	// Record stores the fact. The id is the claim of ConsumedEvents, taken in the same unit of work, so a second
	// delivery never reaches here; a stored id is an error of the store. A refusal by the data itself wraps
	// ErrStoreRejected.
	Record(ctx context.Context, r adherence.Record, receivedAt time.Time) error
}

// AdherenceReader serves the adherence read model and the facts that feed none.
type AdherenceReader interface {
	// Get returns the row with the cancelled flag of its shift, or ErrNotFound.
	Get(ctx context.Context, key adherence.Key) (repository.AdherenceEntry, error)
	// List returns at most f.Limit rows matching the filter in the byte order of (site, scheduled shift id,
	// associate), strictly after f.After. A filter it cannot serve is repository.ErrInvalidAdherenceFilter.
	List(ctx context.Context, f repository.AdherenceFilter) ([]repository.AdherenceEntry, error)
	// Unmatched returns at most f.Limit stored facts that name no site, in the byte order of their CloudEvents id,
	// strictly after f.After.
	Unmatched(ctx context.Context, f repository.UnmatchedAttendanceFilter) ([]repository.UnmatchedAttendance, error)
	// CountUnmatched counts every stored fact that names no site.
	CountUnmatched(ctx context.Context) (int, error)
}

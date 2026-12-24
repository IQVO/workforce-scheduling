package ports

import (
	"context"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ScheduleRepo persists WorkSchedule aggregates by (site, from, to), the assignments inside them. Inside a
// UnitOfWork it joins the transaction carried in ctx. Sites are compared exactly, case included.
type ScheduleRepo interface {
	// Save inserts the schedule when expectedVersion is 0, else updates it only when the stored version is
	// expectedVersion, the version the caller read when it loaded the schedule; another stored version, or no
	// stored schedule, is schedule.ErrConcurrentUpdate. An insert of a key that is stored is
	// schedule.ErrScheduleExists and one whose period overlaps another schedule of the site is
	// schedule.ErrScheduleOverlaps. An assignment whose shift window overlaps another assignment of the same
	// associate, in this or any other schedule, is schedule.ErrDoubleBooked, whichever of two concurrent writers
	// got there second. Pending events are not saved, and the instants are stored as given: an adapter keeps at
	// least microseconds.
	Save(ctx context.Context, s *schedule.WorkSchedule, expectedVersion int64) error
	// Get returns the schedule with its assignments, or ErrNotFound. It is a plain read: it takes no lock.
	Get(ctx context.Context, key schedule.ScheduleKey) (*schedule.WorkSchedule, error)
	// GetForUpdate is Get with the row of the schedule locked until the unit of work ends.
	GetForUpdate(ctx context.Context, key schedule.ScheduleKey) (*schedule.WorkSchedule, error)
	// List returns at most f.Limit summaries ordered by site in byte order and then by first day, strictly after
	// f.After. A filter it cannot serve is repository.ErrInvalidScheduleFilter.
	List(ctx context.Context, f repository.ScheduleFilter) ([]repository.ScheduleSummary, error)
}

// RosterFacts reads, from the other aggregates, the facts the rules of a roster are judged by. Every read is a
// plain read inside the unit of work: it takes no lock.
type RosterFacts interface {
	// Shifts returns the scheduled shifts with those ids; an id that is not stored is missing from the map.
	Shifts(ctx context.Context, ids []shared.ScheduledShiftId) (map[shared.ScheduledShiftId]schedule.ShiftFact, error)
	// Bookings returns, for each associate, the assignments in every schedule except the one named whose shift
	// starts on a day from from to to, both inclusive, whatever the site and the status of the schedule.
	Bookings(ctx context.Context, associates []shared.AssociateId, from, to shared.LocalDate, except schedule.ScheduleKey) (map[shared.AssociateId][]schedule.Booking, error)
	// CancelledAssignments counts, for each schedule, the assignments whose shift is cancelled; a schedule with
	// none is missing from the map.
	CancelledAssignments(ctx context.Context, keys []schedule.ScheduleKey) (map[schedule.ScheduleKey]int, error)
}

// AvailabilityPort is the seam of time off: the windows in which an associate cannot be scheduled. The
// implementation that ships returns none; a later one reads approved time off.
type AvailabilityPort interface {
	// Blocked returns the windows of the associate that overlap the span from..to.
	Blocked(ctx context.Context, associate shared.AssociateId, from, to time.Time) ([]schedule.Window, error)
}

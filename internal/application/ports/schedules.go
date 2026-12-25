package ports

import (
	"context"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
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
// plain read inside the unit of work: it takes no lock. The exceptions are LockAssociates, LockForPublication and
// LockForApproval, which take the locks that make a decision about the time off of an associate and a write that rests on it
// happen one way only (ADR 0017).
type RosterFacts interface {
	// Shifts returns the scheduled shifts with those ids; an id that is not stored is missing from the map.
	Shifts(ctx context.Context, ids []shared.ScheduledShiftId) (map[shared.ScheduledShiftId]schedule.ShiftFact, error)
	// Bookings returns, for each associate, the assignments in every schedule except the one named whose shift
	// starts on a day from from to to, both inclusive, whatever the site and the status of the schedule.
	Bookings(ctx context.Context, associates []shared.AssociateId, from, to shared.LocalDate, except schedule.ScheduleKey) (map[shared.AssociateId][]schedule.Booking, error)
	// CancelledAssignments counts, for each schedule, the assignments whose shift is cancelled; a schedule with
	// none is missing from the map.
	CancelledAssignments(ctx context.Context, keys []schedule.ScheduleKey) (map[schedule.ScheduleKey]int, error)
	// LockAssociates takes, until the unit of work ends, a lock for each associate named, in the order of the lock keys
	// and in one statement, the same lock the save of an assignment takes (ADR 0013). An approval and an assignment of
	// the associate take it BEFORE they read the facts, so the second of the two reads what the first committed. An
	// associate named twice is locked once. A publication does not take it (it would take one for each associate of the
	// roster): it takes LockForPublication.
	LockAssociates(ctx context.Context, associates []shared.AssociateId) error
	// LockForPublication takes, until the unit of work ends, the lock of the time off decisions in SHARED mode: any number of
	// publications hold it together, and no approval does while one does. It is the one lock a publication takes, whatever
	// the size of the roster, BEFORE it reads the facts (ADR 0017).
	LockForPublication(ctx context.Context) error
	// LockForApproval takes the same lock EXCLUSIVELY, after the lock of the associate and before the published assignments
	// are read: it waits for the publications in flight and makes the ones that come later wait for the approval.
	LockForApproval(ctx context.Context) error
	// ApprovedTimeOff returns, for each associate, the windows of its APPROVED time off requests, whatever the site of
	// the request, that overlap the span from..to; an associate with none is missing from the map.
	ApprovedTimeOff(ctx context.Context, associates []shared.AssociateId, from, to time.Time) (map[shared.AssociateId][]schedule.Window, error)
	// PublishedAssignments returns the assignments of the associate in PUBLISHED schedules, whatever the site, whose
	// shift window overlaps the window, in the order of the schedule (site in byte order, then first day) and shift id,
	// at most limit of them, and how many there are in all.
	PublishedAssignments(ctx context.Context, associate shared.AssociateId, window timeoff.Window, limit int) ([]timeoff.AssignmentRef, int, error)
}

// AvailabilityPort is the seam of time off: the windows in which an associate cannot be scheduled. The
// implementation that ships returns none; a later one reads approved time off.
type AvailabilityPort interface {
	// Blocked returns the windows of the associate that overlap the span from..to.
	Blocked(ctx context.Context, associate shared.AssociateId, from, to time.Time) ([]schedule.Window, error)
}

// Package schedule models the roster of a site: the WorkSchedule, the plan of who works which scheduled
// shift in one period of up to 42 days, drafted and then published and amended after. Pure Go, no I/O;
// the aggregate never reads a clock and never reads another aggregate: every command receives the
// time it needs and the facts the rules are judged by (the shifts, the associates' profiles, the
// bookings they hold in other schedules, the windows they cannot work, the policy of the site) as
// plain values the application layer fetched.
package schedule

import (
	"errors"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const (
	// MaxPeriodDays is the longest period of a schedule, both ends included.
	MaxPeriodDays = 42
	// MaxAssignments is the most assignments one schedule holds.
	MaxAssignments = 5000
	// MaxListedViolations is the most violations a refused publication lists; the total is counted.
	MaxListedViolations = 100
)

// Status is the lifecycle state of a WorkSchedule.
type Status string

const (
	// StatusDraft is a roster the planner is still working on; nothing about it is announced.
	StatusDraft Status = "DRAFT"
	// StatusPublished is a roster the site works to. It is terminal: amendments stay in it.
	StatusPublished Status = "PUBLISHED"
)

var (
	// ErrInvalidPeriod is returned for a period whose end is before its start, that spans more than 42 days or whose
	// dates are not real days.
	ErrInvalidPeriod = errors.New("period must be real days, not end before it starts and span at most 42 days")
	// ErrInvalidInstant is returned when a command is given the zero time.
	ErrInvalidInstant = errors.New("the time of a command must not be the zero time")
	// ErrAlreadyPublished is returned when a published schedule is published again.
	ErrAlreadyPublished = errors.New("the schedule is already published")
	// ErrAlreadyAssigned is returned when the associate is assigned to that shift already.
	ErrAlreadyAssigned = errors.New("the associate is already assigned to that shift")
	// ErrNotAssigned is returned when an assignment to remove does not exist.
	ErrNotAssigned = errors.New("the associate is not assigned to that shift")
	// ErrTooManyAssignments is returned when the 5001st assignment would be added.
	ErrTooManyAssignments = errors.New("a schedule holds at most 5000 assignments")
	// ErrShiftOutsideSite is returned for a shift of another site than the schedule's.
	ErrShiftOutsideSite = errors.New("the shift belongs to another site than the schedule")
	// ErrShiftOutsidePeriod is returned for a shift whose date lies outside the period of the schedule.
	ErrShiftOutsidePeriod = errors.New("the shift date lies outside the period of the schedule")
	// ErrInvalidSnapshot is returned when a snapshot breaks an invariant of the aggregate.
	ErrInvalidSnapshot = errors.New("invalid snapshot")
	// ErrScheduleExists is returned by a repository asked to insert a second schedule with the same key.
	ErrScheduleExists = errors.New("a schedule with that site and period already exists")
	// ErrScheduleOverlaps is returned by a repository asked to insert a schedule whose period overlaps another
	// schedule of the same site.
	ErrScheduleOverlaps = errors.New("the period overlaps another schedule of the site")
	// ErrConcurrentUpdate is returned by a repository when a save is based on a version that is no longer the
	// stored one: another writer got there first. It is the value the whole context returns.
	ErrConcurrentUpdate = shared.ErrConcurrentUpdate
)

// The refusals of the scheduling rules. Each is returned by Assign and listed, with the associate and the
// shift, when a publication is refused.
var (
	// ErrNoProfile is returned when the associate has no work profile.
	ErrNoProfile = errors.New("the associate has no work profile")
	// ErrShiftNotSchedulable is returned for a shift that does not exist or is cancelled.
	ErrShiftNotSchedulable = errors.New("the shift does not exist or is cancelled")
	// ErrHomeSiteMismatch is returned when the home site of the associate is not the site of the schedule.
	ErrHomeSiteMismatch = errors.New("the associate is based at another site")
	// ErrQualificationMissing is returned when the intended path names a qualification the associate does not
	// hold on the date of the shift.
	ErrQualificationMissing = errors.New("the associate does not hold the qualification of the intended path on the day of the shift")
	// ErrAssociateUnavailable is returned when the shift overlaps a window the associate cannot work.
	ErrAssociateUnavailable = errors.New("the associate is unavailable during the shift")
	// ErrAssignmentInsideTimeOff is returned when the shift overlaps the window of an approved time off request of the
	// associate (ADR 0017). The time off ends where the shift may begin: windows that only touch do not overlap.
	ErrAssignmentInsideTimeOff = errors.New("the shift overlaps approved time off of the associate")
	// ErrDoubleBooked is returned when the shift overlaps another shift of the associate, in any schedule of any site.
	ErrDoubleBooked = errors.New("the associate is booked on an overlapping shift")
	// ErrRestRule is returned when less than the minimum rest lies between two shifts of the associate.
	ErrRestRule = errors.New("less than the minimum rest lies between two shifts of the associate")
	// ErrWeeklyMinutes is returned when the shifts of an ISO week add up to more than the maximum.
	ErrWeeklyMinutes = errors.New("the associate would work more than the maximum minutes of the week")
	// ErrConsecutiveDays is returned when the associate would work more consecutive days than the maximum.
	ErrConsecutiveDays = errors.New("the associate would work more than the maximum consecutive days")
	// ErrNotPublishable is what a NotPublishableError matches (errors.Is).
	ErrNotPublishable = errors.New("the schedule breaks the scheduling rules and cannot be published")
)

// ScheduleKey identifies a schedule: the site and the closed range of local dates it covers.
type ScheduleKey struct {
	Site shared.SiteCode
	From shared.LocalDate
	To   shared.LocalDate
}

// Validate checks the site, both dates and the length of the period: 1..42 days.
func (k ScheduleKey) Validate() error {
	if !k.Site.Valid() {
		return shared.ErrInvalidSiteCode
	}
	if !k.From.Valid() || !k.To.Valid() {
		return shared.ErrInvalidLocalDate
	}
	if days := k.From.DaysUntil(k.To) + 1; days < 1 || days > MaxPeriodDays {
		return ErrInvalidPeriod
	}
	return nil
}

// Contains reports whether the day lies in the period, both ends included.
func (k ScheduleKey) Contains(day shared.LocalDate) bool {
	return !day.Before(k.From) && !day.After(k.To)
}

// String is site/from/to, the subject and the key of the events of the schedule.
func (k ScheduleKey) String() string {
	return k.Site.String() + "/" + k.From.String() + "/" + k.To.String()
}

// Assignment is a command to put an associate on a scheduled shift, optionally for an intended path.
// IntendedPath is the empty name when there is none.
type Assignment struct {
	Associate    shared.AssociateId
	Shift        shared.ScheduledShiftId
	IntendedPath shared.QualificationName
}

func (a Assignment) validate() error {
	if !a.Associate.Valid() {
		return shared.ErrInvalidAssociateId
	}
	if !a.Shift.Valid() {
		return shared.ErrInvalidScheduledShiftId
	}
	if a.IntendedPath != "" && !a.IntendedPath.Valid() {
		return shared.ErrInvalidQualificationName
	}
	return nil
}

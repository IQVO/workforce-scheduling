// Package rules models the work rules of a site: the longest shift, the shortest rest between two
// shifts, the most minutes in a week, the most consecutive days worked and how many days ahead a
// schedule must be published. Pure Go, no I/O; the aggregate never reads a clock, every command
// receives the time it needs. The policy narrows what the calendar accepts (the longest shift can
// only be shorter than the calendar ceiling) and is published to the fleet as one event.
package rules

import (
	"errors"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Bounds of the five values, inclusive. Each is written as a number, as in the calendar, because
// gremlins reports a constant expression as not covered; a test pins MaxShiftMinutesMax to the
// calendar ceiling it narrows.
const (
	MaxShiftMinutesMin    = 60
	MaxShiftMinutesMax    = 960
	MinRestMinutesMin     = 0
	MinRestMinutesMax     = 2880
	MaxWeeklyMinutesMin   = 60
	MaxWeeklyMinutesMax   = 10080
	MaxConsecutiveDaysMin = 1
	MaxConsecutiveDaysMax = 31
	PublishNoticeDaysMin  = 0
	PublishNoticeDaysMax  = 60
)

var (
	// ErrInvalidMaxShiftMinutes is returned for max_shift_minutes outside 60..960.
	ErrInvalidMaxShiftMinutes = errors.New("max_shift_minutes must be 60..960")
	// ErrInvalidMinRestMinutes is returned for min_rest_minutes outside 0..2880.
	ErrInvalidMinRestMinutes = errors.New("min_rest_minutes must be 0..2880")
	// ErrInvalidMaxWeeklyMinutes is returned for max_weekly_minutes outside 60..10080.
	ErrInvalidMaxWeeklyMinutes = errors.New("max_weekly_minutes must be 60..10080")
	// ErrInvalidMaxConsecutiveDays is returned for max_consecutive_days outside 1..31.
	ErrInvalidMaxConsecutiveDays = errors.New("max_consecutive_days must be 1..31")
	// ErrInvalidPublishNoticeDays is returned for publish_notice_days outside 0..60.
	ErrInvalidPublishNoticeDays = errors.New("publish_notice_days must be 0..60")
	// ErrWeeklyBelowShift is returned when max_weekly_minutes is below max_shift_minutes: a week
	// could not hold one longest shift.
	ErrWeeklyBelowShift = errors.New("max_weekly_minutes must not be below max_shift_minutes")
	// ErrInvalidInstant is returned when a command is given the zero time.
	ErrInvalidInstant = errors.New("the time of a command must not be the zero time")
	// ErrNoChange is returned when a change would leave the policy as it is.
	ErrNoChange = errors.New("the site already has those work rules")
	// ErrInvalidSnapshot is returned when a snapshot breaks an invariant of the aggregate.
	ErrInvalidSnapshot = errors.New("invalid snapshot")
	// ErrPolicyExists is returned by a repository that is asked to insert a second policy for a
	// site. The use case that defines or changes a policy never surfaces it: it reads the policy
	// under lock first and a lost race is ErrConcurrentUpdate.
	ErrPolicyExists = errors.New("a work rule policy for that site already exists")
	// ErrConcurrentUpdate is returned by a repository when a save is based on a version that is no
	// longer the stored one: another writer got there first. It is the very value the calendar
	// returns (shared.ErrConcurrentUpdate).
	ErrConcurrentUpdate = shared.ErrConcurrentUpdate
)

// Rules are the five values of a site policy, all required, whole numbers.
type Rules struct {
	MaxShiftMinutes    int
	MinRestMinutes     int
	MaxWeeklyMinutes   int
	MaxConsecutiveDays int
	PublishNoticeDays  int
}

// Validate checks every value against its range and the one cross-field rule. It reports every
// violation, joined (errors.Is finds each sentinel): the weekly cap is compared with the shift
// only when both are in range on their own.
func (r Rules) Validate() error {
	var errs []error
	shiftOK := r.MaxShiftMinutes >= MaxShiftMinutesMin && r.MaxShiftMinutes <= MaxShiftMinutesMax
	weeklyOK := r.MaxWeeklyMinutes >= MaxWeeklyMinutesMin && r.MaxWeeklyMinutes <= MaxWeeklyMinutesMax
	if !shiftOK {
		errs = append(errs, ErrInvalidMaxShiftMinutes)
	}
	if r.MinRestMinutes < MinRestMinutesMin || r.MinRestMinutes > MinRestMinutesMax {
		errs = append(errs, ErrInvalidMinRestMinutes)
	}
	if !weeklyOK {
		errs = append(errs, ErrInvalidMaxWeeklyMinutes)
	}
	if r.MaxConsecutiveDays < MaxConsecutiveDaysMin || r.MaxConsecutiveDays > MaxConsecutiveDaysMax {
		errs = append(errs, ErrInvalidMaxConsecutiveDays)
	}
	if r.PublishNoticeDays < PublishNoticeDaysMin || r.PublishNoticeDays > PublishNoticeDaysMax {
		errs = append(errs, ErrInvalidPublishNoticeDays)
	}
	if shiftOK && weeklyOK && r.MaxWeeklyMinutes < r.MaxShiftMinutes {
		errs = append(errs, ErrWeeklyBelowShift)
	}
	return errors.Join(errs...)
}

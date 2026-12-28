// Package rules models the work rules of a site: the longest shift, the shortest rest between two
// shifts, the most minutes in a week, the most consecutive days worked and how many days ahead a
// schedule must be published. Pure Go, no I/O; the aggregate never reads a clock, every command
// receives the time it needs. The policy narrows what the calendar accepts (the longest shift can
// only be shorter than the calendar ceiling) and is published to the fleet as one event.
package rules

import (
	"errors"
	"strings"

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
	// RegularShiftMinutesMin is the shortest regular shift a site can name; zero means the site names none.
	RegularShiftMinutesMin = 60
)

var (
	// ErrInvalidRules is what every violation of the values of a policy matches (errors.Is): the
	// range of a field or the one rule between two of them. Validate returns Violations, which lists
	// them; the edge answers one problem for all of them and names the fields in its detail.
	ErrInvalidRules = errors.New("invalid work rules")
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
	// ErrInvalidRegularShiftMinutes is returned for a regular_shift_minutes that is neither absent (zero) nor between 60 and
	// max_shift_minutes.
	ErrInvalidRegularShiftMinutes = errors.New("regular_shift_minutes must be absent or 60..max_shift_minutes")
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
	// site. The use case that defines or changes a policy answers it by running once more as a
	// change over the winner's row; only a second loss is ErrConcurrentUpdate.
	ErrPolicyExists = errors.New("a work rule policy for that site already exists")
	// ErrConcurrentUpdate is returned by a repository when a save is based on a version that is no
	// longer the stored one: another writer got there first. It is the very value the calendar
	// returns (shared.ErrConcurrentUpdate).
	ErrConcurrentUpdate = shared.ErrConcurrentUpdate
)

// Rules are the values of a site policy: the five required whole numbers and the optional regular shift.
type Rules struct {
	MaxShiftMinutes    int
	MinRestMinutes     int
	MaxWeeklyMinutes   int
	MaxConsecutiveDays int
	PublishNoticeDays  int
	// RegularShiftMinutes is the length of a shift up to which the minutes are regular; the minutes of a shift beyond it are
	// overtime. Zero means the site defines none (no overtime is computed for it). It is a threshold of ONE shift: no value
	// of it depends on a person or on a week.
	RegularShiftMinutes int
}

// Violations is every rule a set of values breaks, in the order of the fields. errors.Is finds each
// sentinel in it and ErrInvalidRules for all of them; its text names every offending field, joined by
// "; ".
type Violations []error

// Error lists the violations, each of which starts with the name of its field.
func (v Violations) Error() string {
	parts := make([]string, len(v))
	for i, e := range v {
		parts[i] = e.Error()
	}
	return strings.Join(parts, "; ")
}

// Unwrap exposes every violation to errors.Is and errors.As.
func (v Violations) Unwrap() []error { return v }

// Is makes a list of violations match ErrInvalidRules.
func (v Violations) Is(target error) bool { return target == ErrInvalidRules }

// Validate checks every value against its range and the one cross-field rule. It reports every
// violation as Violations (nil when there is none): the weekly cap is compared with the shift only
// when both are in range on their own.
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
	errs = append(errs, r.crossFieldErrors(shiftOK, weeklyOK)...)
	if len(errs) == 0 {
		return nil
	}
	return Violations(errs)
}

// crossFieldErrors are the violations that compare one value with another: the weekly cap below the shift, and the regular shift.
func (r Rules) crossFieldErrors(shiftOK, weeklyOK bool) []error {
	var errs []error
	if shiftOK && weeklyOK && r.MaxWeeklyMinutes < r.MaxShiftMinutes {
		errs = append(errs, ErrWeeklyBelowShift)
	}
	if !r.regularShiftOK(shiftOK) {
		errs = append(errs, ErrInvalidRegularShiftMinutes)
	}
	return errs
}

// regularShiftOK judges the optional regular shift: absent, or from 60 up to the longest shift. When the longest shift is
// itself out of range only the calendar ceiling bounds it, so one wrong value is not reported twice.
func (r Rules) regularShiftOK(shiftOK bool) bool {
	if r.RegularShiftMinutes == 0 {
		return true
	}
	ceiling := MaxShiftMinutesMax
	if shiftOK {
		ceiling = r.MaxShiftMinutes
	}
	return r.RegularShiftMinutes >= RegularShiftMinutesMin && r.RegularShiftMinutes <= ceiling
}

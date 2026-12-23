// Package calendar models the shift calendar of a site: the ShiftPattern that says
// which weekdays a shift runs and at which local clock times, and the ScheduledShift
// that is one dated occurrence of it (or a one-off declared shift). Pure Go, no I/O;
// the aggregates never read a clock, every command receives the time it needs.
package calendar

import (
	"errors"
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const (
	// MinShiftMinutes is the shortest shift, in minutes.
	MinShiftMinutes = 30
	// MaxShiftMinutes is the domain ceiling of a shift, in minutes (16 hours, written as a
	// number because gremlins reports a constant expression as not covered). A per-site maximum
	// from a work-rule policy can only narrow it.
	MaxShiftMinutes = 960
	// MaxScheduleRangeDays is the longest range of dates a pattern is expanded over.
	MaxScheduleRangeDays = 92
	// MaxBreaks is the most breaks a shift carries.
	MaxBreaks = 4
	// MinBreakMinutes and MaxBreakMinutes bound one break.
	MinBreakMinutes = 5
	MaxBreakMinutes = 240
	// MaxNameLength is the longest pattern name, in characters.
	MaxNameLength = 60
)

var (
	// ErrInvalidBreaks is returned when a list of breaks breaks one of its invariants.
	ErrInvalidBreaks = errors.New("breaks must be at most 4, each 5..240 minutes, inside the shift, in order and apart, and shorter than the shift in total")
	// ErrInvalidWindow is returned when a shift window is not valid: start equal to end, an
	// overnight flag that disagrees with the clock times, whole minutes broken, or a
	// length outside 30 minutes..16 hours.
	ErrInvalidWindow = errors.New("shift window must end after it starts, agree with the overnight flag and last 30 minutes to 16 hours")
	// ErrInvalidName is returned when a pattern name is blank, too long or holds a control character.
	ErrInvalidName = errors.New("pattern name must be 1..60 characters without control characters")
	// ErrInvalidZone is returned for a zone that is not an IANA name.
	ErrInvalidZone = errors.New("zone must be an IANA time zone name")
	// ErrInvalidWeekdays is returned for an empty set of weekdays or a value outside Sunday..Saturday.
	ErrInvalidWeekdays = errors.New("weekdays must be a non-empty set of Sunday..Saturday")
	// ErrInvalidPattern is returned when a shift is to be scheduled from no pattern at all.
	ErrInvalidPattern = errors.New("a shift pattern is required")
	// ErrPatternRetired is returned by a command on a retired pattern.
	ErrPatternRetired = errors.New("shift pattern is retired")
	// ErrPatternDoesNotRun is returned when the pattern does not run on the requested weekday.
	ErrPatternDoesNotRun = errors.New("shift pattern does not run on that date")
	// ErrInvalidRange is returned for a range that ends before it starts or spans more than 92 days.
	ErrInvalidRange = errors.New("date range must not end before it starts and spans at most 92 days")
	// ErrInvalidSnapshot is returned when a snapshot breaks an invariant of its aggregate.
	ErrInvalidSnapshot = errors.New("invalid snapshot")
	// ErrShiftCancelled is returned by a change to a cancelled shift.
	ErrShiftCancelled = errors.New("shift is cancelled")
	// ErrShiftStarted is returned when a shift is rescheduled at or after its start.
	ErrShiftStarted = errors.New("shift has already started")
	// ErrShiftDateChanged is returned when a reschedule would move the shift to another local day.
	ErrShiftDateChanged = errors.New("a shift never moves to another day: cancel it and schedule another")
	// ErrNoChange is returned when a reschedule would leave the shift as it is.
	ErrNoChange = errors.New("shift already has that window and those breaks")
	// ErrAlreadyCancelled is returned when a cancelled shift is cancelled again.
	ErrAlreadyCancelled = errors.New("shift is already cancelled")
	// ErrShiftEnded is returned when a shift is cancelled at or after its end.
	ErrShiftEnded = errors.New("shift has already ended")
	// ErrConcurrentUpdate is returned by a repository when a save is based on a version that is no
	// longer the stored one, or inserts a key that already exists: another writer got there first.
	ErrConcurrentUpdate = shared.ErrConcurrentUpdate
	// ErrShiftAlreadyScheduled is returned when a shift with the same site, local date and shift
	// code exists already, cancelled or not.
	ErrShiftAlreadyScheduled = errors.New("a shift with that site, date and code is already scheduled")
)

// PlannedBreak is one break of a shift. OffsetMinutes counts from the shift start.
type PlannedBreak struct {
	OffsetMinutes int
	Minutes       int
	Paid          bool
}

// ValidateBreaks checks a list of breaks against the length of the shift, in minutes: at
// most four, each 5..240 minutes, starting at or after the shift start and ending inside it,
// strictly ordered and not touching, and shorter than the shift in total.
func ValidateBreaks(breaks []PlannedBreak, lengthMinutes int) error {
	if len(breaks) > MaxBreaks {
		return ErrInvalidBreaks
	}
	total := 0
	for i, b := range breaks {
		if b.Minutes < MinBreakMinutes || b.Minutes > MaxBreakMinutes || b.OffsetMinutes < 0 || b.OffsetMinutes+b.Minutes > lengthMinutes {
			return ErrInvalidBreaks
		}
		if i > 0 && b.OffsetMinutes <= breaks[i-1].OffsetMinutes+breaks[i-1].Minutes {
			return ErrInvalidBreaks
		}
		total += b.Minutes
	}
	if total >= lengthMinutes {
		return ErrInvalidBreaks
	}
	return nil
}

// copyBreaks returns an independent copy; an empty list becomes nil.
func copyBreaks(breaks []PlannedBreak) []PlannedBreak {
	if len(breaks) == 0 {
		return nil
	}
	return slices.Clone(breaks)
}

// Window is the span of one shift as two instants carrying their zone offset.
type Window struct {
	Start time.Time
	End   time.Time
}

// lengthMinutes returns the whole minutes between two instants (zero or negative when the end is
// not after the start, which lengthInRange refuses, so no separate ordering check is needed).
func lengthMinutes(start, end time.Time) int { return int(end.Sub(start) / time.Minute) }

func lengthInRange(minutes int) bool {
	return minutes >= MinShiftMinutes && minutes <= MaxShiftMinutes
}

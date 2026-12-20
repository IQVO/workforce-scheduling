package calendar

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Event is a domain event raised by a ScheduledShift.
type Event interface {
	// EventName returns the past-tense name of the event.
	EventName() string
}

// ShiftScheduled is raised when a shift is scheduled and again after every change to its
// window or breaks. It carries the full current state: a consumer keeps the highest Version.
type ShiftScheduled struct {
	ScheduledShiftId shared.ScheduledShiftId
	Site             shared.SiteCode
	Date             shared.LocalDate
	Code             shared.ShiftCode
	Start            time.Time
	End              time.Time
	Breaks           []PlannedBreak
	PatternVersion   shared.Version
	Version          shared.Version
	OccurredAt       time.Time
}

// EventName returns "ShiftScheduled".
func (ShiftScheduled) EventName() string { return "ShiftScheduled" }

// ShiftCancelled is raised when a shift is cancelled.
type ShiftCancelled struct {
	ScheduledShiftId shared.ScheduledShiftId
	Site             shared.SiteCode
	Date             shared.LocalDate
	Code             shared.ShiftCode
	Reason           shared.ReasonCode
	Version          shared.Version
	OccurredAt       time.Time
}

// EventName returns "ShiftCancelled".
func (ShiftCancelled) EventName() string { return "ShiftCancelled" }

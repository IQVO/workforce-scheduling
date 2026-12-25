// Package timeoff models the TimeOffRequest of an associate: the span of time the associate asks not to be scheduled,
// the reason as a code from a closed list, and the decision that makes the request count. An APPROVED request blocks
// the roster (the schedule package refuses an assignment inside it) and is refused while a published assignment lies in
// its window. Pure Go, no I/O: the aggregate never reads a clock or another aggregate, every command receives the time
// and the facts it is judged by as plain values.
package timeoff

import (
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const (
	// MaxWindowDays is the longest window of a request, in days.
	MaxWindowDays = 366
	// MaxWindowMinutes is MaxWindowDays as the minutes a window given as two instants may last (written as a number:
	// gremlins reports a constant expression as not covered).
	MaxWindowMinutes = 527040
	// MaxElapsedMinutes is the longest a window can last in elapsed time: 366 local days written as dates last an hour
	// longer than 366 times 24 hours across the clock change that turns the clocks back. It is the bound the aggregate
	// and the table hold every window to, whichever way it was written.
	MaxElapsedMinutes = 527100
	// MaxListedAssignments is the most assignments a refused approval names; the total is counted.
	MaxListedAssignments = 100
)

var (
	// ErrInvalidWindow is returned for a window that is empty, longer than 366 days, not made of whole minutes, outside the
	// years 2000 to 2100, or written as dates in a zone where midnight does not exist on the day.
	ErrInvalidWindow = errors.New("time off window must start before it ends, last at most 366 days, be whole minutes and lie in the years 2000 to 2100")
	// ErrNoMidnight is the ErrInvalidWindow of a window written as dates in a zone where midnight does not exist on the first
	// day or on the day after the last (the clocks go forward at midnight): the planner writes it as two instants.
	ErrNoMidnight = fmt.Errorf("%w: midnight does not exist in the zone on one of the days", ErrInvalidWindow)
	// ErrInvalidReason is returned for a reason that is not in the closed list.
	ErrInvalidReason = errors.New("time off reason must be one of the codes of the list")
	// ErrInvalidId is returned for an id that is not a canonical lower-case version 7 uuid.
	ErrInvalidId = errors.New("time off id must be a canonical lower-case version 7 uuid")
	// ErrInvalidInstant is returned when a command is given the zero time.
	ErrInvalidInstant = errors.New("the time of a command must not be the zero time")
	// ErrIllegalTransition is returned by a command the state of the request does not allow. TransitionError wraps it.
	ErrIllegalTransition = errors.New("the request is not in a state that allows that decision")
	// ErrOverlapsSchedule is returned when approving a request whose window holds an assignment of a published schedule.
	// OverlapsScheduleError wraps it and names the assignments.
	ErrOverlapsSchedule = errors.New("the window holds assignments of published schedules: remove them first")
	// ErrInvalidSnapshot is returned when a snapshot breaks an invariant of the aggregate.
	ErrInvalidSnapshot = errors.New("invalid snapshot")
	// ErrConcurrentUpdate is returned by a repository when a save is based on a version that is no longer the stored one.
	ErrConcurrentUpdate = shared.ErrConcurrentUpdate
)

// State is the lifecycle state of a TimeOffRequest.
type State string

const (
	// StateRequested is a request nobody decided yet. It blocks nothing.
	StateRequested State = "REQUESTED"
	// StateApproved is a request that blocks the roster in its window.
	StateApproved State = "APPROVED"
	// StateDeclined is a refused request. It is terminal.
	StateDeclined State = "DECLINED"
	// StateCancelled is a request withdrawn before or after its approval. It is terminal and blocks nothing.
	StateCancelled State = "CANCELLED"
)

// Valid reports whether the state is one of the four.
func (s State) Valid() bool {
	switch s {
	case StateRequested, StateApproved, StateDeclined, StateCancelled:
		return true
	}
	return false
}

// Reason is why the associate is away, a code from a closed list and never free text. The list holds no health reason on
// purpose: the roster needs to know that the associate is away, not why, and a code that names an illness is health data
// this context has no use for. Sick leave is PERSONAL.
type Reason string

const (
	ReasonAnnualLeave Reason = "ANNUAL_LEAVE"
	ReasonPersonal    Reason = "PERSONAL"
	ReasonFamily      Reason = "FAMILY"
	ReasonPublicDuty  Reason = "PUBLIC_DUTY"
	ReasonStudy       Reason = "STUDY"
	ReasonUnpaid      Reason = "UNPAID"
	ReasonOther       Reason = "OTHER"
)

// Reasons returns the closed list, in the order the documents show it.
func Reasons() []Reason {
	return []Reason{ReasonAnnualLeave, ReasonPersonal, ReasonFamily, ReasonPublicDuty, ReasonStudy, ReasonUnpaid, ReasonOther}
}

// ParseReason reads a code of the list, exactly as written: no trimming and no case folding.
func ParseReason(v string) (Reason, error) {
	for _, r := range Reasons() {
		if string(r) == v {
			return r, nil
		}
	}
	return "", ErrInvalidReason
}

// Valid reports whether the reason is in the list.
func (r Reason) Valid() bool {
	_, err := ParseReason(string(r))
	return err == nil
}

// String returns the code.
func (r Reason) String() string { return string(r) }

// Id identifies a request: a canonical lower-case version 7 uuid minted by this context.
type Id string

// NewId validates an id.
func NewId(raw string) (Id, error) {
	if !shared.ScheduledShiftId(raw).Valid() {
		return "", ErrInvalidId
	}
	return Id(raw), nil
}

// Valid reports whether the id is a canonical lower-case version 7 uuid.
func (i Id) Valid() bool { return shared.ScheduledShiftId(i).Valid() }

// String returns the id.
func (i Id) String() string { return string(i) }

// Window is the span the associate is away: start included, end excluded, both whole minutes in UTC. A Window made by
// the constructors is never empty and never longer than MaxElapsedMinutes.
type Window struct {
	Start time.Time
	End   time.Time
}

// Overlaps reports whether the two windows share a moment: windows that only touch do not overlap.
func (w Window) Overlaps(o Window) bool { return w.Start.Before(o.End) && o.Start.Before(w.End) }

// Minutes is the length of the window in whole minutes of elapsed time.
func (w Window) Minutes() int { return int(w.End.Sub(w.Start) / time.Minute) }

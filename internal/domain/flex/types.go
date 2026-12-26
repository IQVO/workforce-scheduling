// Package flex models the FlexOffer: a site's offer of extra heads on one scheduled shift and path, driven by the gap or the
// surplus the coverage shows. A VET (voluntary extra time) offers an associate who is NOT scheduled on the shift an assignment;
// a VTO (voluntary time off) offers an associate who is scheduled on it to leave. The offer holds the heads offered, an open
// window, a reason code and the acceptances, which are facts of the offer and never exceed the heads offered. Pure Go, no I/O:
// the aggregate never reads a clock or another aggregate, every command receives the time and the facts it is judged by
// (the shift and the coverage of the path) as plain values.
package flex

import (
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const (
	// MaxHeads is the most heads one offer holds.
	MaxHeads = 100
	// MaxWindowMinutes is the longest an open window lasts: 14 days (written as a number: gremlins reports a constant
	// expression as not covered).
	MaxWindowMinutes = 20160
)

var (
	// ErrInvalidId is returned for an id that is not a canonical lower-case version 7 uuid.
	ErrInvalidId = errors.New("flex offer id must be a canonical lower-case version 7 uuid")
	// ErrInvalidKind is returned for a kind that is neither VET nor VTO.
	ErrInvalidKind = errors.New("flex offer kind must be VET or VTO")
	// ErrInvalidReason is returned for a reason that is not in the closed list of the kind.
	ErrInvalidReason = errors.New("flex offer reason must be one of the codes of the list of its kind")
	// ErrInvalidHeads is returned for heads below one or above MaxHeads.
	ErrInvalidHeads = errors.New("flex offer heads must be from 1 to 100")
	// ErrInvalidWindow is returned for an open window that is empty, longer than 14 days, not made of whole minutes,
	// outside the years 2000 to 2100 or already over.
	ErrInvalidWindow = errors.New("flex offer window must start before it ends, be whole minutes, last at most 14 days, lie in the years 2000 to 2100 and end after now")
	// ErrWindowAfterShift is returned for a window that ends after the shift starts (VET) or after the shift ends (VTO).
	ErrWindowAfterShift = errors.New("a VET window must close by the start of the shift and a VTO window by its end")
	// ErrInvalidInstant is returned when a command is given the zero time.
	ErrInvalidInstant = errors.New("the time of a command must not be the zero time")
	// ErrSiteMismatch is returned for an offer of another site than the shift's.
	ErrSiteMismatch = errors.New("the shift belongs to another site than the offer")
	// ErrShiftCancelled is returned for an offer on a cancelled shift.
	ErrShiftCancelled = errors.New("the shift is cancelled")
	// ErrNoGap is returned for a VET when the coverage of the shift and path shows no open gap.
	ErrNoGap = errors.New("the coverage of the shift and path has no open gap")
	// ErrNoSurplus is returned for a VTO when the coverage of the shift and path shows no surplus.
	ErrNoSurplus = errors.New("the coverage of the shift and path has no surplus")
	// ErrHeadsAboveCap is returned when the heads offered exceed the gap (VET) or the surplus (VTO). HeadsAboveCapError wraps it.
	ErrHeadsAboveCap = errors.New("the heads offered exceed what the coverage allows")
	// ErrIllegalTransition is returned by a command the state of the offer does not allow. TransitionError wraps it.
	ErrIllegalTransition = errors.New("the offer is not open")
	// ErrOutsideWindow is returned for an acceptance before the window opens or at or after it closes.
	ErrOutsideWindow = errors.New("the offer is not open at this time")
	// ErrOpenOfferExists is returned when an open offer already holds the scheduled shift and path.
	ErrOpenOfferExists = errors.New("an open offer already holds that scheduled shift and path")
	// ErrNotScheduled is returned for the acceptance of a VTO by an associate who is not scheduled on the shift and path.
	ErrNotScheduled = errors.New("the associate is not scheduled on that shift and path")
	// ErrScheduleNotPublished is returned when the roster the shift belongs to is not published, or no roster holds the shift.
	ErrScheduleNotPublished = errors.New("no published schedule holds the shift")
	// ErrInvalidSnapshot is returned when a snapshot breaks an invariant of the aggregate.
	ErrInvalidSnapshot = errors.New("invalid snapshot")
	// ErrConcurrentUpdate is returned by a repository when a save is based on a version that is no longer the stored one.
	ErrConcurrentUpdate = shared.ErrConcurrentUpdate
)

// Kind says which way an offer moves the roster.
type Kind string

const (
	// KindVET is voluntary extra time: an associate not scheduled on the shift is offered an assignment.
	KindVET Kind = "VET"
	// KindVTO is voluntary time off: an associate scheduled on the shift is offered to leave.
	KindVTO Kind = "VTO"
)

// Valid reports whether the kind is VET or VTO.
func (k Kind) Valid() bool { return k == KindVET || k == KindVTO }

// ParseKind reads a kind exactly as written.
func ParseKind(v string) (Kind, error) {
	if k := Kind(v); k.Valid() {
		return k, nil
	}
	return "", ErrInvalidKind
}

// State is the lifecycle state of an offer.
type State string

const (
	// StateOpen is an offer that takes acceptances.
	StateOpen State = "OPEN"
	// StateFilled is an offer whose heads are all accepted. It is terminal.
	StateFilled State = "FILLED"
	// StateClosed is an offer closed before it filled. It is terminal.
	StateClosed State = "CLOSED"
)

// Valid reports whether the state is one of the three.
func (s State) Valid() bool { return s == StateOpen || s == StateFilled || s == StateClosed }

// Reason is why the offer was made: a code of a closed list, never free text, so no free text and no personal detail ever
// travels with an offer. A VET and a VTO have lists of their own.
type Reason string

const (
	ReasonUnderstaffed Reason = "UNDERSTAFFED"
	ReasonAbsences     Reason = "ABSENCES"
	ReasonDemandSpike  Reason = "DEMAND_SPIKE"
	ReasonOverstaffed  Reason = "OVERSTAFFED"
	ReasonLowVolume    Reason = "LOW_VOLUME"
	ReasonPlanChange   Reason = "PLAN_CHANGE"
	ReasonOther        Reason = "OTHER"
)

// ReasonsFor returns the closed list of the kind, in the order the documents show it; nil for a kind that is not one.
func ReasonsFor(k Kind) []Reason {
	switch k {
	case KindVET:
		return []Reason{ReasonUnderstaffed, ReasonAbsences, ReasonDemandSpike, ReasonPlanChange, ReasonOther}
	case KindVTO:
		return []Reason{ReasonOverstaffed, ReasonLowVolume, ReasonPlanChange, ReasonOther}
	}
	return nil
}

// ParseReason reads a code of the kind's list, exactly as written: no trimming and no case folding.
func ParseReason(k Kind, v string) (Reason, error) {
	for _, r := range ReasonsFor(k) {
		if string(r) == v {
			return r, nil
		}
	}
	return "", ErrInvalidReason
}

// String returns the code.
func (r Reason) String() string { return string(r) }

// CloseReason says how an offer ended: FILLED when the last head was accepted, or the code of the closure.
type CloseReason string

const (
	// CloseFilled is the end of an offer whose heads were all accepted.
	CloseFilled CloseReason = "FILLED"
	// CloseGapClosed is the closure of a VET by the coverage change that closed the gap.
	CloseGapClosed CloseReason = "GAP_CLOSED"
	// CloseSurplusGone is the closure of a VTO by the coverage change that took the surplus.
	CloseSurplusGone CloseReason = "SURPLUS_GONE"
	// CloseShiftCancelled is the closure by the cancellation of the shift.
	CloseShiftCancelled CloseReason = "SHIFT_CANCELLED"
	// CloseShiftRescheduled is the closure by a reschedule of the shift that left the window of the offer past its bound: a VET
	// must close by the start of the shift and a VTO by its end.
	CloseShiftRescheduled CloseReason = "SHIFT_RESCHEDULED"
	// CloseWithdrawn is the closure by a planner while the window is open.
	CloseWithdrawn CloseReason = "WITHDRAWN"
	// CloseWindowEnded is the closure of an offer whose window is over.
	CloseWindowEnded CloseReason = "WINDOW_ENDED"
)

// String returns the code.
func (c CloseReason) String() string { return string(c) }

// validFor reports whether the code may close an offer of the kind that was not filled: a gap closes a VET only and a
// surplus gone ends a VTO only.
func (c CloseReason) validFor(k Kind) bool {
	switch c {
	case CloseGapClosed:
		return k == KindVET
	case CloseSurplusGone:
		return k == KindVTO
	case CloseShiftCancelled, CloseShiftRescheduled, CloseWithdrawn, CloseWindowEnded:
		return true
	}
	return false
}

// Id identifies an offer: a canonical lower-case version 7 uuid minted by this context.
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

// Window is the span the offer takes acceptances: opens included, closes excluded, whole minutes in UTC.
type Window struct {
	Opens  time.Time
	Closes time.Time
}

// Minutes is the length of the window in whole minutes.
func (w Window) Minutes() int { return int(w.Closes.Sub(w.Opens) / time.Minute) }

// Contains reports whether the instant is inside the window: at the opening it is, at the closing it is not.
func (w Window) Contains(t time.Time) bool { return !t.Before(w.Opens) && t.Before(w.Closes) }

func wholeMinute(t time.Time) bool { return t.Second() == 0 && t.Nanosecond() == 0 }

// valid is the shape every window of an aggregate holds, whichever way it was made.
func (w Window) valid() bool {
	if !wholeMinute(w.Opens) || !wholeMinute(w.Closes) {
		return false
	}
	if w.Opens.Year() < shared.MinYear || w.Closes.Year() > shared.MaxYear {
		return false
	}
	m := w.Minutes()
	return m >= 1 && m <= MaxWindowMinutes
}

// Shift is what an offer needs to know of its scheduled shift: where it is, when it runs and whether it was cancelled.
type Shift struct {
	Site      shared.SiteCode
	Start     time.Time
	End       time.Time
	Cancelled bool
}

// Coverage is what an offer reads of the coverage of its shift and path: the heads the plan requires and the heads of the
// published rosters. Known is false while no plan names the key; SiteMismatch marks a plan of another site than the shift.
// Neither a gap nor a surplus is claimed for a row that is not known or is a mismatch: it is a data problem, not a flag to act on.
type Coverage struct {
	Known        bool
	SiteMismatch bool
	Required     int
	Published    int
}

func (c Coverage) usable() bool { return c.Known && !c.SiteMismatch }

// Gap is the heads still missing, 0 when the row cannot be acted on.
func (c Coverage) Gap() int {
	if !c.usable() {
		return 0
	}
	return max(0, c.Required-c.Published)
}

// Surplus is the published heads above the required ones, 0 when the row cannot be acted on.
func (c Coverage) Surplus() int {
	if !c.usable() {
		return 0
	}
	return max(0, c.Published-c.Required)
}

// TransitionError is the refusal of a command the state does not allow; errors.Is matches ErrIllegalTransition.
type TransitionError struct {
	State State
}

// Error names the state.
func (e *TransitionError) Error() string {
	return fmt.Sprintf("%v: the offer is %s", ErrIllegalTransition, e.State)
}

// Is makes the error match ErrIllegalTransition.
func (e *TransitionError) Is(target error) bool { return target == ErrIllegalTransition }

// HeadsAboveCapError is the refusal of heads above the gap or the surplus; errors.Is matches ErrHeadsAboveCap.
type HeadsAboveCapError struct {
	Heads int
	Cap   int
}

// Error names the heads and the cap.
func (e *HeadsAboveCapError) Error() string {
	return fmt.Sprintf("%v: %d heads against a cap of %d", ErrHeadsAboveCap, e.Heads, e.Cap)
}

// Is makes the error match ErrHeadsAboveCap.
func (e *HeadsAboveCapError) Is(target error) bool { return target == ErrHeadsAboveCap }

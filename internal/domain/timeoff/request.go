package timeoff

import (
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// AssignmentRef names an assignment of a published schedule that lies inside the window of a request: the schedule, the
// associate's shift. It carries nothing else, so a refusal tells the planner what to remove and no more.
type AssignmentRef struct {
	Site             shared.SiteCode
	From             shared.LocalDate
	To               shared.LocalDate
	ScheduledShiftId shared.ScheduledShiftId
}

// Facts are what approving a request is judged by: the assignments of published schedules the associate holds inside the
// window, as the application layer read them under the lock of the associate, and how many there are in all (the list can
// be cut to MaxListedAssignments).
type Facts struct {
	Assignments []AssignmentRef
	Total       int
}

// TransitionError is the refusal of a decision the state does not allow; errors.Is matches ErrIllegalTransition.
type TransitionError struct {
	From State
	To   State
}

// Error names the two states.
func (e *TransitionError) Error() string {
	return fmt.Sprintf("%v: %s to %s", ErrIllegalTransition, e.From, e.To)
}

// Is makes the error match ErrIllegalTransition.
func (e *TransitionError) Is(target error) bool { return target == ErrIllegalTransition }

// OverlapsScheduleError is the refusal of an approval over published assignments: the first MaxListedAssignments and how
// many there are in all; errors.Is matches ErrOverlapsSchedule.
type OverlapsScheduleError struct {
	Assignments []AssignmentRef
	Total       int
}

// Error says how many assignments there are.
func (e *OverlapsScheduleError) Error() string {
	return fmt.Sprintf("%v: %d assignments", ErrOverlapsSchedule, e.Total)
}

// Is makes the error match ErrOverlapsSchedule.
func (e *OverlapsScheduleError) Is(target error) bool { return target == ErrOverlapsSchedule }

// AsOverlapsSchedule returns the *OverlapsScheduleError inside err, if any.
func AsOverlapsSchedule(err error) (*OverlapsScheduleError, bool) {
	var o *OverlapsScheduleError
	if errors.As(err, &o) {
		return o, true
	}
	return nil, false
}

// Request is a TimeOffRequest. Its identity is the id. The legal transitions are REQUESTED to APPROVED, DECLINED or
// CANCELLED and APPROVED to CANCELLED; every other decision is a *TransitionError. Every accepted command bumps the version
// by one. Only an approval raises an event (TimeOffApproved); a request, a decline and a cancellation stay internal. A
// refused command changes nothing and raises nothing.
type Request struct {
	id          Id
	site        shared.SiteCode
	associate   shared.AssociateId
	window      Window
	reason      Reason
	state       State
	version     shared.Version
	requestedAt time.Time
	approvedAt  time.Time
	declinedAt  time.Time
	cancelledAt time.Time
	updatedAt   time.Time
	events      []Event
}

// Submit creates a request at version 1 in the state REQUESTED. now stamps it and must not be the zero time. No event is
// raised. The window is the value of InstantWindow or DateWindow.
func Submit(id Id, site shared.SiteCode, associate shared.AssociateId, window Window, reason Reason, now time.Time) (*Request, error) {
	switch {
	case !id.Valid():
		return nil, ErrInvalidId
	case !site.Valid():
		return nil, shared.ErrInvalidSiteCode
	case !associate.Valid():
		return nil, shared.ErrInvalidAssociateId
	case !window.valid():
		return nil, ErrInvalidWindow
	case !reason.Valid():
		return nil, ErrInvalidReason
	case now.IsZero():
		return nil, ErrInvalidInstant
	}
	return &Request{
		id: id, site: site, associate: associate, window: window, reason: reason, state: StateRequested, version: 1,
		requestedAt: now, updatedAt: now,
	}, nil
}

// Approve makes a REQUESTED request count: from now on the roster refuses an assignment inside its window. The facts must
// hold the assignments of published schedules the associate has inside the window: with any, the approval is refused
// whole with an *OverlapsScheduleError that names them and nothing changes. The state is judged first. On success the
// version moves once and TimeOffApproved is raised.
func (r *Request) Approve(f Facts, now time.Time) error {
	if err := r.check(StateApproved, now); err != nil {
		return err
	}
	if f.Total > 0 || len(f.Assignments) > 0 {
		return &OverlapsScheduleError{Assignments: listed(f.Assignments), Total: max(f.Total, len(f.Assignments))}
	}
	now = r.touch(now)
	r.state, r.approvedAt = StateApproved, now
	r.events = append(r.events, TimeOffApproved{
		Site: r.site, TimeOffId: r.id, AssociateId: r.associate, From: r.window.Start, To: r.window.End,
		Reason: r.reason, Version: r.version, OccurredAt: now,
	})
	return nil
}

// Decline refuses a REQUESTED request. It is terminal and raises nothing.
func (r *Request) Decline(now time.Time) error {
	if err := r.check(StateDeclined, now); err != nil {
		return err
	}
	now = r.touch(now)
	r.state, r.declinedAt = StateDeclined, now
	return nil
}

// Cancel withdraws a REQUESTED or APPROVED request. It is terminal and raises nothing: whoever read TimeOffApproved is told
// nothing (ADR 0017 records why no consumer needs it yet).
func (r *Request) Cancel(now time.Time) error {
	if err := r.check(StateCancelled, now); err != nil {
		return err
	}
	now = r.touch(now)
	r.state, r.cancelledAt = StateCancelled, now
	return nil
}

// allowed lists the states a decision may be taken from.
var allowed = map[State][]State{
	StateApproved:  {StateRequested},
	StateDeclined:  {StateRequested},
	StateCancelled: {StateRequested, StateApproved},
}

// Allows reports whether the transition from one state to another is one of the four legal ones.
func Allows(from, to State) bool {
	for _, f := range allowed[to] {
		if f == from {
			return true
		}
	}
	return false
}

func (r *Request) check(to State, now time.Time) error {
	if now.IsZero() {
		return ErrInvalidInstant
	}
	if !Allows(r.state, to) {
		return &TransitionError{From: r.state, To: to}
	}
	return nil
}

func listed(a []AssignmentRef) []AssignmentRef {
	return append([]AssignmentRef(nil), a[:min(len(a), MaxListedAssignments)]...)
}

// touch bumps the version and moves the update time; a now behind the last change (the clocks of two instances differ)
// is taken as that change, so the request and its events never go back in time.
func (r *Request) touch(now time.Time) time.Time {
	if now.Before(r.updatedAt) {
		now = r.updatedAt
	}
	r.updatedAt = now
	r.version = r.version.Next()
	return now
}

// PullEvents returns the events raised since the last call and forgets them.
func (r *Request) PullEvents() []Event {
	events := r.events
	r.events = nil
	return events
}

// Id returns the identity of the request.
func (r Request) Id() Id { return r.id }

// Site returns the site the request was made at.
func (r Request) Site() shared.SiteCode { return r.site }

// Associate returns the associate who asks.
func (r Request) Associate() shared.AssociateId { return r.associate }

// Window returns the span asked for.
func (r Request) Window() Window { return r.window }

// Reason returns the reason code.
func (r Request) Reason() Reason { return r.reason }

// State returns the lifecycle state.
func (r Request) State() State { return r.state }

// Version returns the version of the request.
func (r Request) Version() shared.Version { return r.version }

// RequestedAt returns the time the request was made.
func (r Request) RequestedAt() time.Time { return r.requestedAt }

// ApprovedAt returns the time of the approval, the zero time when the request was never approved.
func (r Request) ApprovedAt() time.Time { return r.approvedAt }

// DeclinedAt returns the time of the decline, the zero time unless declined.
func (r Request) DeclinedAt() time.Time { return r.declinedAt }

// CancelledAt returns the time of the cancellation, the zero time unless cancelled.
func (r Request) CancelledAt() time.Time { return r.cancelledAt }

// UpdatedAt returns the time of the last effective change.
func (r Request) UpdatedAt() time.Time { return r.updatedAt }

// Blocks reports whether the request keeps the associate off the roster: only an APPROVED one does.
func (r Request) Blocks() bool { return r.state == StateApproved }

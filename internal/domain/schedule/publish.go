package schedule

import (
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Violation is one rule one assignment breaks, as a refused publication lists it. Detail holds numbers only.
type Violation struct {
	Err       error
	Associate shared.AssociateId
	Shift     shared.ScheduledShiftId
	Detail    string
}

// NotPublishableError is the refusal of a publication: the first MaxListedViolations violations in the order of
// associate, shift and rule, and how many there are in all. errors.Is matches ErrNotPublishable.
type NotPublishableError struct {
	Violations []Violation
	Total      int
}

// Error says how many violations there are.
func (e *NotPublishableError) Error() string {
	return fmt.Sprintf("%v: %d violations", ErrNotPublishable, e.Total)
}

// Is makes the error match ErrNotPublishable.
func (e *NotPublishableError) Is(target error) bool { return target == ErrNotPublishable }

// Publish publishes the schedule, all or nothing. The facts must hold every shift and associate of the roster. The
// window of each shift is refreshed from the facts first (the calendar can reschedule a shift after it was
// assigned), then every assignment is judged by the rules of Assign against the whole roster and the other
// bookings; a roster with a violation is refused whole with a *NotPublishableError listing them, and nothing
// changes. A published schedule is ErrAlreadyPublished. On success the version moves once and the events are
// SchedulePublished followed by one AssociateScheduled per assignment, none of them late, all at that version.
func (s *WorkSchedule) Publish(f Facts, now time.Time) error {
	return s.PublishBy(f, now, shared.Initiator{})
}

// PublishBy is Publish for a publication an agent caused: SchedulePublished carries the initiator (the zero Initiator
// stamps nothing). Only that event carries it; the AssociateScheduled events of the publication stay as they are. A
// refused publication stamps nothing, as it raises nothing.
func (s *WorkSchedule) PublishBy(f Facts, now time.Time, by shared.Initiator) error {
	if now.IsZero() {
		return ErrInvalidInstant
	}
	if s.status == StatusPublished {
		return ErrAlreadyPublished
	}
	refreshed := s.refreshed(f)
	if err := s.judge(refreshed, f); err != nil {
		return err
	}
	now = s.touch(now)
	s.entries, s.status, s.publishedAt = refreshed, StatusPublished, now
	s.events = append(s.events, SchedulePublished{
		Site: s.key.Site, From: s.key.From, To: s.key.To, Version: s.version, AssignmentCount: len(s.entries), OccurredAt: now, InitiatedBy: by,
	})
	for _, e := range sortedEntries(s.entries) {
		s.events = append(s.events, s.scheduledEvent(e, false, now))
	}
	return nil
}

// refreshed copies the entries with the window of each shift as the facts give it now.
func (s *WorkSchedule) refreshed(f Facts) map[entryKey]Entry {
	out := make(map[entryKey]Entry, len(s.entries))
	for k, e := range s.entries {
		if shift, ok := f.Shifts[e.Shift]; ok && shift.Window.End.After(shift.Window.Start) {
			e.Window = Window{Start: shift.Window.Start.UTC(), End: shift.Window.End.UTC()}
		}
		out[k] = e
	}
	return out
}

// judge checks every entry and returns the *NotPublishableError of the breaches, nil when there are none.
func (s *WorkSchedule) judge(entries map[entryKey]Entry, f Facts) error {
	var listed []Violation
	total := 0
	for _, e := range sortedEntries(entries) {
		for _, b := range check(s.key.Site, e, s.peersOf(e, entries, f), f) {
			total++
			if len(listed) < MaxListedViolations {
				listed = append(listed, Violation{Err: b.err, Associate: e.Associate, Shift: e.Shift, Detail: b.detail})
			}
		}
	}
	if total == 0 {
		return nil
	}
	return &NotPublishableError{Violations: listed, Total: total}
}

// AsNotPublishable returns the *NotPublishableError inside err, if any.
func AsNotPublishable(err error) (*NotPublishableError, bool) {
	var np *NotPublishableError
	if errors.As(err, &np) {
		return np, true
	}
	return nil, false
}

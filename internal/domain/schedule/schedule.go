package schedule

import (
	"cmp"
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Entry is an assignment as the schedule keeps it: the assignment and a snapshot of the window of its shift,
// so the rules are judged without reading the calendar again.
type Entry struct {
	Associate    shared.AssociateId
	Shift        shared.ScheduledShiftId
	IntendedPath shared.QualificationName
	Date         shared.LocalDate
	Window       Window
}

type entryKey struct {
	associate shared.AssociateId
	shift     shared.ScheduledShiftId
}

func (e Entry) key() entryKey { return entryKey{e.Associate, e.Shift} }

// WorkSchedule is the roster of one site for one period. Its identity is the key. Every effective command bumps
// the version by one. A draft is private working state and raises no event; a published schedule raises one
// event per effective amendment. A refused command changes nothing and raises nothing.
type WorkSchedule struct {
	key         ScheduleKey
	status      Status
	version     shared.Version
	lateChanges int
	openedAt    time.Time
	updatedAt   time.Time
	publishedAt time.Time
	entries     map[entryKey]Entry
	events      []Event
}

// Open creates a draft schedule at version 1. now stamps it and must not be the zero time. No event is raised.
// Whether a schedule of that period, or one that overlaps it, exists is for the caller to check.
func Open(key ScheduleKey, now time.Time) (*WorkSchedule, error) {
	if err := key.Validate(); err != nil {
		return nil, err
	}
	if now.IsZero() {
		return nil, ErrInvalidInstant
	}
	return &WorkSchedule{
		key: key, status: StatusDraft, version: 1, openedAt: now, updatedAt: now, entries: map[entryKey]Entry{},
	}, nil
}

// Assign puts the associate on the shift. The facts must hold the shift and the associate. The shift must be
// of the site and start inside the period; it must not be cancelled; the associate must have a profile, be
// based at the site, hold the qualification of the intended path on the day, not be blocked and not break
// the rules of the site's policy (see check). The first rule broken is the error, errors.Is finds it. In a
// published schedule the assignment is an amendment: AssociateScheduled is raised, flagged late when the
// shift starts before now plus the notice days of the policy, and a late one is counted.
func (s *WorkSchedule) Assign(a Assignment, f Facts, now time.Time) error {
	if now.IsZero() {
		return ErrInvalidInstant
	}
	if err := a.validate(); err != nil {
		return err
	}
	if _, dup := s.entries[(entryKey{a.Associate, a.Shift})]; dup {
		return ErrAlreadyAssigned
	}
	if len(s.entries) >= MaxAssignments {
		return ErrTooManyAssignments
	}
	e, err := s.entryFor(a, f)
	if err != nil {
		return err
	}
	if breaches := check(s.key.Site, e, s.peersOf(e, s.entries, f), f); len(breaches) > 0 {
		return breaches[0]
	}
	now = s.touch(now)
	s.entries[e.key()] = e
	if s.status == StatusPublished {
		s.amended(now, f, e, true)
	}
	return nil
}

// entryFor builds the entry of an assignment from the shift fact and refuses a shift that cannot be in this schedule.
func (s *WorkSchedule) entryFor(a Assignment, f Facts) (Entry, error) {
	shift, ok := f.Shifts[a.Shift]
	if !ok || !shift.Window.End.After(shift.Window.Start) {
		return Entry{}, ErrShiftNotSchedulable
	}
	if shift.Site != s.key.Site {
		return Entry{}, ErrShiftOutsideSite
	}
	if !s.key.Contains(shift.Date) {
		return Entry{}, ErrShiftOutsidePeriod
	}
	return Entry{
		Associate: a.Associate, Shift: a.Shift, IntendedPath: a.IntendedPath, Date: shift.Date,
		Window: Window{Start: shift.Window.Start.UTC(), End: shift.Window.End.UTC()},
	}, nil
}

// peersOf lists the other shifts of the entry's associate: the ones in the given entries and the bookings
// of the facts.
func (s *WorkSchedule) peersOf(e Entry, entries map[entryKey]Entry, f Facts) []slot {
	var out []slot
	for k, o := range entries {
		if o.Associate == e.Associate && k != e.key() {
			out = append(out, slot{o.Date, o.Window})
		}
	}
	for _, b := range f.Associates[e.Associate].Others {
		if b.Shift != e.Shift {
			out = append(out, slot{b.Date, b.Window})
		}
	}
	return out
}

// Unassign takes the associate off the shift. A pair that is not assigned is ErrNotAssigned. In a published
// schedule it is an amendment: AssociateUnscheduled is raised, flagged late like Assign does with the policy
// of the facts.
func (s *WorkSchedule) Unassign(associate shared.AssociateId, shift shared.ScheduledShiftId, f Facts, now time.Time) error {
	if now.IsZero() {
		return ErrInvalidInstant
	}
	if !associate.Valid() {
		return shared.ErrInvalidAssociateId
	}
	if !shift.Valid() {
		return shared.ErrInvalidScheduledShiftId
	}
	k := entryKey{associate, shift}
	e, ok := s.entries[k]
	if !ok {
		return ErrNotAssigned
	}
	now = s.touch(now)
	delete(s.entries, k)
	if s.status == StatusPublished {
		s.amended(now, f, e, false)
	}
	return nil
}

// touch bumps the version and moves the update time; a now behind the last change (the clocks of two
// instances differ) is taken as that change, so the schedule and its events never go back in time.
func (s *WorkSchedule) touch(now time.Time) time.Time {
	if now.Before(s.updatedAt) {
		now = s.updatedAt
	}
	s.updatedAt = now
	s.version = s.version.Next()
	return now
}

// amended raises the event of an amendment of a published schedule and counts it when it is late.
func (s *WorkSchedule) amended(now time.Time, f Facts, e Entry, scheduled bool) {
	notice := time.Duration(0)
	if f.Rules != nil {
		notice = time.Duration(f.Rules.PublishNoticeDays) * 24 * time.Hour
	}
	late := e.Window.Start.Before(now.Add(notice))
	if late {
		s.lateChanges++
	}
	if scheduled {
		s.events = append(s.events, s.scheduledEvent(e, late, now))
		return
	}
	s.events = append(s.events, AssociateUnscheduled(s.scheduledEvent(e, late, now)))
}

// PullEvents returns the events raised since the last call and forgets them.
func (s *WorkSchedule) PullEvents() []Event {
	events := s.events
	s.events = nil
	return events
}

// Key returns the identity of the schedule.
func (s WorkSchedule) Key() ScheduleKey { return s.key }

// Status returns the lifecycle state.
func (s WorkSchedule) Status() Status { return s.status }

// Version returns the version of the schedule.
func (s WorkSchedule) Version() shared.Version { return s.version }

// LateChanges returns how many amendments came inside the notice days of the policy.
func (s WorkSchedule) LateChanges() int { return s.lateChanges }

// OpenedAt returns the time the schedule was opened.
func (s WorkSchedule) OpenedAt() time.Time { return s.openedAt }

// UpdatedAt returns the time of the last effective change.
func (s WorkSchedule) UpdatedAt() time.Time { return s.updatedAt }

// PublishedAt returns the time of the publication, the zero time for a draft.
func (s WorkSchedule) PublishedAt() time.Time { return s.publishedAt }

// Has reports whether the associate is assigned to the shift.
func (s WorkSchedule) Has(associate shared.AssociateId, shift shared.ScheduledShiftId) bool {
	_, ok := s.entries[entryKey{associate, shift}]
	return ok
}

// Entries returns the assignments sorted by associate and then shift, byte order.
func (s WorkSchedule) Entries() []Entry { return sortedEntries(s.entries) }

func sortedEntries(m map[entryKey]Entry) []Entry {
	out := make([]Entry, 0, len(m))
	for _, e := range m {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b Entry) int {
		if a.Associate != b.Associate {
			return cmp.Compare(a.Associate, b.Associate)
		}
		return cmp.Compare(a.Shift, b.Shift)
	})
	return out
}

package schedule

import (
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// AssignmentSnapshot is the persisted form of one assignment: the shift window as two instants in UTC and the
// local day the shift starts on.
type AssignmentSnapshot struct {
	AssociateId      string
	ScheduledShiftId string
	IntendedPath     string
	Date             string
	ShiftStart       time.Time
	ShiftEnd         time.Time
}

// Snapshot is the persisted form of a WorkSchedule: the dates are YYYY-MM-DD, PublishedAt is the zero time for a
// draft and the assignments are sorted by associate and shift.
type Snapshot struct {
	Site        string
	From        string
	To          string
	Status      string
	Version     int64
	LateChanges int
	OpenedAt    time.Time
	UpdatedAt   time.Time
	PublishedAt time.Time
	Assignments []AssignmentSnapshot
}

// Snapshot returns the persisted form of the schedule. Pending events are not part of it.
func (s WorkSchedule) Snapshot() Snapshot {
	entries := s.Entries()
	out := make([]AssignmentSnapshot, 0, len(entries))
	for _, e := range entries {
		out = append(out, AssignmentSnapshot{
			AssociateId: e.Associate.String(), ScheduledShiftId: e.Shift.String(), IntendedPath: e.IntendedPath.String(),
			Date: e.Date.String(), ShiftStart: e.Window.Start, ShiftEnd: e.Window.End,
		})
	}
	return Snapshot{
		Site: s.key.Site.String(), From: s.key.From.String(), To: s.key.To.String(), Status: string(s.status),
		Version: int64(s.version), LateChanges: s.lateChanges, OpenedAt: s.openedAt, UpdatedAt: s.updatedAt,
		PublishedAt: s.publishedAt, Assignments: out,
	}
}

// Restore rebuilds a schedule from its snapshot and re-checks every invariant; any broken invariant is
// ErrInvalidSnapshot (wrapping the cause when there is one). The restored schedule has no pending events.
func Restore(snap Snapshot) (*WorkSchedule, error) {
	from, err := shared.ParseLocalDate(snap.From)
	if err != nil {
		return nil, snapshotError(err)
	}
	to, err := shared.ParseLocalDate(snap.To)
	if err != nil {
		return nil, snapshotError(err)
	}
	s := &WorkSchedule{
		key: ScheduleKey{Site: shared.SiteCode(snap.Site), From: from, To: to}, status: Status(snap.Status),
		version: shared.Version(snap.Version), lateChanges: snap.LateChanges, openedAt: snap.OpenedAt,
		updatedAt: snap.UpdatedAt, publishedAt: snap.PublishedAt, entries: map[entryKey]Entry{},
	}
	if err := s.key.Validate(); err != nil {
		return nil, snapshotError(err)
	}
	if !s.validLifecycle() || len(snap.Assignments) > MaxAssignments {
		return nil, ErrInvalidSnapshot
	}
	for _, as := range snap.Assignments {
		e, err := s.restoreEntry(as)
		if err != nil {
			return nil, snapshotError(err)
		}
		if _, dup := s.entries[e.key()]; dup {
			return nil, ErrInvalidSnapshot
		}
		s.entries[e.key()] = e
	}
	return s, nil
}

// validLifecycle checks the status, the version, the counter and the three instants against each other.
func (s *WorkSchedule) validLifecycle() bool {
	if s.version < 1 || s.lateChanges < 0 || s.openedAt.IsZero() || s.updatedAt.Before(s.openedAt) {
		return false
	}
	switch s.status {
	case StatusDraft:
		return s.publishedAt.IsZero() && s.lateChanges == 0
	case StatusPublished:
		return !s.publishedAt.Before(s.openedAt) && !s.publishedAt.After(s.updatedAt) && s.version >= 2
	}
	return false
}

func (s *WorkSchedule) restoreEntry(as AssignmentSnapshot) (Entry, error) {
	day, err := shared.ParseLocalDate(as.Date)
	if err != nil {
		return Entry{}, err
	}
	e := Entry{
		Associate: shared.AssociateId(as.AssociateId), Shift: shared.ScheduledShiftId(as.ScheduledShiftId),
		IntendedPath: shared.QualificationName(as.IntendedPath), Date: day, Window: Window{Start: as.ShiftStart, End: as.ShiftEnd},
	}
	if err := (Assignment{Associate: e.Associate, Shift: e.Shift, IntendedPath: e.IntendedPath}).validate(); err != nil {
		return Entry{}, err
	}
	if !s.key.Contains(day) {
		return Entry{}, ErrShiftOutsidePeriod
	}
	if e.Window.Start.IsZero() || !e.Window.End.After(e.Window.Start) {
		return Entry{}, ErrShiftNotSchedulable
	}
	return e, nil
}

func snapshotError(cause error) error { return fmt.Errorf("%w: %w", ErrInvalidSnapshot, cause) }

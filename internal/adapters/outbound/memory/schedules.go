package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

type schedKey struct{ site, from, to string }

func snapKey(snap schedule.Snapshot) schedKey { return schedKey{snap.Site, snap.From, snap.To} }

func keyFor(key schedule.ScheduleKey) schedKey {
	return schedKey{key.Site.String(), key.From.String(), key.To.String()}
}

// scheduleRow is a schedule as a database keeps it: the snapshot with every instant in UTC (a timestamptz keeps the
// instant and not the zone it was written in).
type scheduleRow struct{ snap schedule.Snapshot }

func toScheduleRow(snap schedule.Snapshot) scheduleRow {
	snap.OpenedAt, snap.UpdatedAt = snap.OpenedAt.UTC(), snap.UpdatedAt.UTC()
	if !snap.PublishedAt.IsZero() {
		snap.PublishedAt = snap.PublishedAt.UTC()
	}
	snap.Assignments = slices.Clone(snap.Assignments)
	for i, a := range snap.Assignments {
		snap.Assignments[i].ShiftStart, snap.Assignments[i].ShiftEnd = a.ShiftStart.UTC(), a.ShiftEnd.UTC()
	}
	return scheduleRow{snap: snap}
}

func (r scheduleRow) restore() (*schedule.WorkSchedule, error) {
	snap := r.snap
	snap.Assignments = slices.Clone(snap.Assignments)
	return schedule.Restore(snap)
}

// Schedules returns the ports.ScheduleRepo view of the store.
func (s *Store) Schedules() ports.ScheduleRepo { return schedules{s} }

type schedules struct{ s *Store }

// Save inserts when expected is 0 (schedule.ErrScheduleExists for a stored key, schedule.ErrScheduleOverlaps for a
// period that overlaps another schedule of the site) and updates when expected is the stored version
// (schedule.ErrConcurrentUpdate otherwise, and for no stored schedule). An assignment whose window overlaps another
// assignment of the associate, in any schedule, is schedule.ErrDoubleBooked: the twin enforces under its lock the
// rule the database enforces with an exclusion constraint.
func (r schedules) Save(ctx context.Context, sc *schedule.WorkSchedule, expected int64) (err error) {
	row := toScheduleRow(sc.Snapshot())
	r.s.locked(ctx, func() { err = r.save(row, expected) })
	return err
}

func (r schedules) save(row scheduleRow, expected int64) error {
	k := snapKey(row.snap)
	cur, exists := r.s.st.schedules[k]
	if expected == 0 {
		if exists {
			return schedule.ErrScheduleExists
		}
		if r.overlapsPeriod(row.snap) {
			return schedule.ErrScheduleOverlaps
		}
	} else if !exists || cur.snap.Version != expected {
		return schedule.ErrConcurrentUpdate
	}
	if r.doubleBooked(k, row.snap) {
		return schedule.ErrDoubleBooked
	}
	r.s.st.schedules[k] = row
	return nil
}

// overlapsPeriod reports whether another schedule of the site covers a day of the new one (dates compare as text).
func (r schedules) overlapsPeriod(snap schedule.Snapshot) bool {
	for k, o := range r.s.st.schedules {
		if k.site == snap.Site && o.snap.From <= snap.To && snap.From <= o.snap.To {
			return true
		}
	}
	return false
}

// doubleBooked reports whether an assignment of the snapshot overlaps another assignment of the same associate, in
// another schedule or in the snapshot itself.
func (r schedules) doubleBooked(own schedKey, snap schedule.Snapshot) bool {
	for i, a := range snap.Assignments {
		for _, b := range snap.Assignments[i+1:] {
			if a.AssociateId == b.AssociateId && overlap(a, b) {
				return true
			}
		}
		for k, o := range r.s.st.schedules {
			if k == own {
				continue
			}
			for _, b := range o.snap.Assignments {
				if a.AssociateId == b.AssociateId && overlap(a, b) {
					return true
				}
			}
		}
	}
	return false
}

func overlap(a, b schedule.AssignmentSnapshot) bool {
	return a.ShiftStart.Before(b.ShiftEnd) && b.ShiftStart.Before(a.ShiftEnd)
}

func (r schedules) Get(ctx context.Context, key schedule.ScheduleKey) (out *schedule.WorkSchedule, err error) {
	r.s.locked(ctx, func() {
		row, ok := r.s.st.schedules[keyFor(key)]
		if !ok {
			err = fmt.Errorf("%w: work schedule %s", ports.ErrNotFound, key)
			return
		}
		out, err = row.restore()
	})
	return out, err
}

// GetForUpdate is Get: a unit of work holds the whole store for its duration.
func (r schedules) GetForUpdate(ctx context.Context, key schedule.ScheduleKey) (*schedule.WorkSchedule, error) {
	return r.Get(ctx, key)
}

func (r schedules) List(ctx context.Context, f repository.ScheduleFilter) ([]repository.ScheduleSummary, error) {
	if f.Limit < 1 || (f.Status != "" && f.Status != schedule.StatusDraft && f.Status != schedule.StatusPublished) {
		return nil, repository.ErrInvalidScheduleFilter
	}
	var rows []scheduleRow
	r.s.locked(ctx, func() {
		for _, row := range r.s.st.schedules {
			if matchesSchedule(row.snap, f) {
				rows = append(rows, row)
			}
		}
	})
	slices.SortFunc(rows, func(a, b scheduleRow) int {
		return cmp.Or(cmp.Compare(a.snap.Site, b.snap.Site), cmp.Compare(a.snap.From, b.snap.From))
	})
	out := make([]repository.ScheduleSummary, 0, min(f.Limit, len(rows)))
	for _, row := range rows[:min(f.Limit, len(rows))] {
		sc, err := row.restore()
		if err != nil {
			return nil, err
		}
		out = append(out, repository.ScheduleSummary{
			Key: sc.Key(), Status: sc.Status(), Version: int64(sc.Version()), LateChanges: sc.LateChanges(), AssignmentCount: len(row.snap.Assignments),
			OpenedAt: sc.OpenedAt(), UpdatedAt: sc.UpdatedAt(), PublishedAt: sc.PublishedAt(),
		})
	}
	return out, nil
}

// matchesSchedule applies the filter's narrowing fields and its keyset position (site bytes, then first day).
func matchesSchedule(s schedule.Snapshot, f repository.ScheduleFilter) bool {
	if (f.Site != "" && s.Site != f.Site.String()) || (f.Status != "" && s.Status != string(f.Status)) {
		return false
	}
	if f.After == nil {
		return true
	}
	return cmp.Or(cmp.Compare(s.Site, f.After.Site.String()), cmp.Compare(s.From, f.After.From.String())) > 0
}

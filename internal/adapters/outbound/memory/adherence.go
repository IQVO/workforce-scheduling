package memory

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// attendanceRow is a stored attendance fact with the instant it was received.
type attendanceRow struct {
	rec        adherence.Record
	receivedAt time.Time
}

// Adherence returns the ports.AdherenceStore view of the store. The twin holds the whole store for the length of a
// unit of work, so it takes no row locks; it reads and writes in the byte order of the keys all the same.
func (s *Store) Adherence() ports.AdherenceStore { return adherenceStore{s} }

type adherenceStore struct{ s *Store }

// windowOf turns an assignment of a snapshot into the assignment the judgement reads; the caller holds the lock.
func (a adherenceStore) assignment(key schedule.ScheduleKey, snap schedule.AssignmentSnapshot) (adherence.Assignment, error) {
	day, err := shared.ParseLocalDate(snap.Date)
	if err != nil {
		return adherence.Assignment{}, err
	}
	shift := shared.ScheduledShiftId(snap.ScheduledShiftId)
	return adherence.Assignment{
		Key: adherence.Key{Shift: shift, Associate: shared.AssociateId(snap.AssociateId)}, Site: key.Site, From: key.From, To: key.To, Day: day,
		Start: snap.ShiftStart.UTC(), End: snap.ShiftEnd.UTC(), ShiftCancel: a.s.cancelled(shift),
	}, nil
}

func (a adherenceStore) LoadSchedule(ctx context.Context, key schedule.ScheduleKey) (sc adherence.Scope, err error) {
	a.s.locked(ctx, func() {
		row, ok := a.s.st.schedules[keyFor(key)]
		if !ok || row.snap.Status != string(schedule.StatusPublished) {
			return
		}
		var who map[shared.AssociateId]bool
		var from, to time.Time
		if sc.Assignments, who, from, to, err = a.assignmentsOf(key, row.snap, ""); err != nil {
			return
		}
		for _, r := range a.s.st.adherence {
			if r.Site == key.Site && r.From == key.From && r.To == key.To {
				sc.Stored = append(sc.Stored, r)
				who[r.Associate] = true
			}
		}
		sc.Events = a.s.events(func(r adherence.Record) bool {
			return r.Site == key.Site && who[r.Associate] && !r.At.Before(from.Add(-adherence.StartLead())) && !r.At.After(to.Add(adherence.MaxPairSpan()))
		})
	})
	return sc, err
}

// assignmentsOf turns the assignments of a snapshot (only the ones of one associate when named) into what the
// judgement reads, with the associates met and the span of the windows. The caller holds the lock.
func (a adherenceStore) assignmentsOf(key schedule.ScheduleKey, snap schedule.Snapshot, only string) (out []adherence.Assignment, who map[shared.AssociateId]bool, from, to time.Time, err error) {
	who = map[shared.AssociateId]bool{}
	for _, as := range snap.Assignments {
		if only != "" && as.AssociateId != only {
			continue
		}
		var x adherence.Assignment
		if x, err = a.assignment(key, as); err != nil {
			return nil, nil, from, to, err
		}
		out = append(out, x)
		who[x.Associate] = true
		if from.IsZero() || x.Start.Before(from) {
			from = x.Start
		}
		if to.IsZero() || x.End.After(to) {
			to = x.End
		}
	}
	return out, who, from, to, nil
}

// events returns the stored facts that match, as the judgement reads them. The caller holds the lock.
func (s *Store) events(match func(adherence.Record) bool) []adherence.Attendance {
	var out []adherence.Attendance
	for _, f := range s.st.attendance {
		if match(f.rec) {
			out = append(out, f.rec.Attendance())
		}
	}
	return out
}

func (a adherenceStore) LoadAssociate(ctx context.Context, site shared.SiteCode, who shared.AssociateId, at time.Time) (sc adherence.Scope, err error) {
	lo, hi := at.Add(-adherence.Horizon()), at.Add(adherence.Horizon())
	a.s.locked(ctx, func() {
		if sc.Assignments, err = a.windowsOf(site, who, lo, hi); err != nil {
			return
		}
		for _, r := range a.s.st.adherence {
			if r.Site == site && r.Associate == who && r.Start.Before(hi) && r.End.After(lo) {
				sc.Stored = append(sc.Stored, r)
			}
		}
		sc.Events = a.s.events(func(r adherence.Record) bool {
			return r.Site == site && r.Associate == who && !r.At.Before(lo) && !r.At.After(hi)
		})
	})
	return sc, err
}

// windowsOf returns the assignments of the associate in the published schedules of the site whose window overlaps
// lo..hi. The caller holds the lock.
func (a adherenceStore) windowsOf(site shared.SiteCode, who shared.AssociateId, lo, hi time.Time) (out []adherence.Assignment, err error) {
	for _, row := range a.s.st.schedules {
		if row.snap.Site != site.String() || row.snap.Status != string(schedule.StatusPublished) {
			continue
		}
		key := schedule.ScheduleKey{Site: site, From: mustDay(row.snap.From), To: mustDay(row.snap.To)}
		as, _, _, _, err := a.assignmentsOf(key, row.snap, who.String())
		if err != nil {
			return nil, err
		}
		for _, x := range as {
			if x.Start.Before(hi) && x.End.After(lo) {
				out = append(out, x)
			}
		}
	}
	return out, nil
}

func mustDay(s string) shared.LocalDate {
	d, err := shared.ParseLocalDate(s)
	if err != nil {
		panic(err)
	}
	return d
}

// Save implements ports.AdherenceStore with the same guard as the table: a row is written over the version before it.
func (a adherenceStore) Save(ctx context.Context, rows []adherence.Row) (err error) {
	a.s.locked(ctx, func() {
		for _, r := range rows {
			if cur := a.s.st.adherence[r.Key]; cur.Version != r.Version-1 {
				err = fmt.Errorf("%w: adherence of %s", shared.ErrConcurrentUpdate, r.Shift)
				return
			}
			r.Start, r.End, r.EvaluatedAt = r.Start.UTC(), r.End.UTC(), r.EvaluatedAt.UTC()
			a.s.st.adherence[r.Key] = r
		}
	})
	return err
}

func (a adherenceStore) ClaimDue(ctx context.Context, now time.Time, noShowAfter time.Duration) (entry repository.AdherenceEntry, found bool, err error) {
	a.s.locked(ctx, func() {
		for _, r := range a.s.st.adherence {
			due := r.Status == adherence.Pending && !r.Start.Add(noShowAfter).After(now)
			if due && (!found || r.Start.Before(entry.Start) || (r.Start.Equal(entry.Start) && r.Compare(entry.Key) < 0)) {
				entry, found = repository.AdherenceEntry{Row: r, ShiftCancelled: a.s.cancelled(r.Shift)}, true
			}
		}
	})
	return entry, found, nil
}

// AttendanceCopy returns the ports.AttendanceCopy view of the store.
func (s *Store) AttendanceCopy() ports.AttendanceCopy { return attendanceCopy{s} }

type attendanceCopy struct{ s *Store }

func (c attendanceCopy) Record(ctx context.Context, r adherence.Record, receivedAt time.Time) (err error) {
	c.s.locked(ctx, func() {
		if _, dup := c.s.st.attendance[r.ID]; dup {
			err = fmt.Errorf("attendance %q is stored already", r.ID)
			return
		}
		c.s.st.attendance[r.ID] = attendanceRow{rec: r.Normalised(), receivedAt: receivedAt.UTC()}
	})
	return err
}

// AdherenceRows returns the stored rows in the byte order of their keys: a test reads the table as it is.
func (s *Store) AdherenceRows() []adherence.Row {
	var out []adherence.Row
	s.locked(context.Background(), func() {
		for _, r := range s.st.adherence {
			out = append(out, r)
		}
	})
	slices.SortFunc(out, func(a, b adherence.Row) int { return a.Compare(b.Key) })
	return out
}

// AttendanceFacts returns the stored attendance facts in the byte order of their ids: a test reads the copy as it is.
func (s *Store) AttendanceFacts() []adherence.Record {
	var out []adherence.Record
	s.locked(context.Background(), func() {
		for _, a := range s.st.attendance {
			out = append(out, a.rec)
		}
	})
	slices.SortFunc(out, func(a, b adherence.Record) int { return strings.Compare(a.ID, b.ID) })
	return out
}

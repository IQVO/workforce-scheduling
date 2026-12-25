package memory

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// Roster returns the ports.RosterFacts view of the store: plain reads of the calendar and of the schedules.
func (s *Store) Roster() ports.RosterFacts { return roster{s} }

type roster struct{ s *Store }

func (r roster) Shifts(ctx context.Context, ids []shared.ScheduledShiftId) (map[shared.ScheduledShiftId]schedule.ShiftFact, error) {
	out := make(map[shared.ScheduledShiftId]schedule.ShiftFact, len(ids))
	var err error
	r.s.locked(ctx, func() {
		for _, id := range ids {
			row, ok := r.s.st.shifts[id.String()]
			if !ok {
				continue
			}
			var date shared.LocalDate
			if date, err = shared.ParseLocalDate(row.snap.Date); err != nil {
				return
			}
			out[id] = schedule.ShiftFact{
				Id: id, Site: shared.SiteCode(row.snap.Site), Date: date, Window: schedule.Window{Start: row.snap.Start, End: row.snap.End},
				Cancelled: row.snap.Status == string(calendar.ShiftStatusCancelled),
			}
		}
	})
	return out, err
}

func (r roster) Bookings(ctx context.Context, associates []shared.AssociateId, from, to shared.LocalDate, except schedule.ScheduleKey) (map[shared.AssociateId][]schedule.Booking, error) {
	want := make(map[string]bool, len(associates))
	for _, a := range associates {
		want[a.String()] = true
	}
	out := map[shared.AssociateId][]schedule.Booking{}
	var err error
	r.s.locked(ctx, func() {
		for k, row := range r.s.st.schedules {
			if k == keyFor(except) {
				continue
			}
			if err = collectBookings(row.snap, want, from, to, out); err != nil {
				return
			}
		}
	})
	return out, err
}

// collectBookings adds the assignments of the snapshot of the wanted associates whose day lies in from..to.
func collectBookings(snap schedule.Snapshot, want map[string]bool, from, to shared.LocalDate, out map[shared.AssociateId][]schedule.Booking) error {
	for _, a := range snap.Assignments {
		if !want[a.AssociateId] {
			continue
		}
		date, err := shared.ParseLocalDate(a.Date)
		if err != nil {
			return err
		}
		if date.Before(from) || date.After(to) {
			continue
		}
		id := shared.AssociateId(a.AssociateId)
		out[id] = append(out[id], schedule.Booking{
			Shift: shared.ScheduledShiftId(a.ScheduledShiftId), Date: date, Window: schedule.Window{Start: a.ShiftStart, End: a.ShiftEnd},
		})
	}
	return nil
}

func (r roster) CancelledAssignments(ctx context.Context, keys []schedule.ScheduleKey) (map[schedule.ScheduleKey]int, error) {
	out := map[schedule.ScheduleKey]int{}
	r.s.locked(ctx, func() {
		for _, key := range keys {
			row, ok := r.s.st.schedules[keyFor(key)]
			if !ok {
				continue
			}
			for _, a := range row.snap.Assignments {
				if sh, ok := r.s.st.shifts[a.ScheduledShiftId]; ok && sh.snap.Status == string(calendar.ShiftStatusCancelled) {
					out[key]++
				}
			}
		}
	})
	return out, nil
}

// LockAssociates takes no lock: a unit of work of the twin holds the whole store for its duration, so two decisions never
// interleave.
func (r roster) LockAssociates(context.Context, []shared.AssociateId) error { return nil }

// LockForPublication and LockForApproval take no lock either, for the same reason.
func (r roster) LockForPublication(context.Context) error { return nil }
func (r roster) LockForApproval(context.Context) error    { return nil }

// ApprovedTimeOff returns the windows of the APPROVED requests of the associates that overlap the span.
func (r roster) ApprovedTimeOff(ctx context.Context, associates []shared.AssociateId, from, to time.Time) (map[shared.AssociateId][]schedule.Window, error) {
	want := make(map[string]bool, len(associates))
	for _, a := range associates {
		want[a.String()] = true
	}
	span := schedule.Window{Start: from, End: to}
	out := map[shared.AssociateId][]schedule.Window{}
	if !to.After(from) { // an empty span shares no moment with anything, as an empty range does in the database
		return out, nil
	}
	r.s.locked(ctx, func() {
		for _, row := range r.s.st.timeoffs {
			w := schedule.Window{Start: row.snap.WindowStart, End: row.snap.WindowEnd}
			if row.snap.State == string(timeoff.StateApproved) && want[row.snap.AssociateId] && w.Overlaps(span) {
				id := shared.AssociateId(row.snap.AssociateId)
				out[id] = append(out[id], w)
			}
		}
	})
	for _, ws := range out {
		slices.SortFunc(ws, func(a, b schedule.Window) int { return a.Start.Compare(b.Start) })
	}
	return out, nil
}

// PublishedAssignments returns the assignments of the associate in published schedules whose window overlaps the one
// given, in the order of the schedule and the shift, the first limit of them, and how many there are in all.
func (r roster) PublishedAssignments(ctx context.Context, associate shared.AssociateId, window timeoff.Window, limit int) ([]timeoff.AssignmentRef, int, error) {
	var all []timeoff.AssignmentRef
	var err error
	span := schedule.Window{Start: window.Start, End: window.End}
	r.s.locked(ctx, func() {
		for _, row := range r.s.st.schedules {
			if row.snap.Status != string(schedule.StatusPublished) {
				continue
			}
			for _, a := range row.snap.Assignments {
				if a.AssociateId != associate.String() || !(schedule.Window{Start: a.ShiftStart, End: a.ShiftEnd}).Overlaps(span) {
					continue
				}
				var ref timeoff.AssignmentRef
				if ref, err = assignmentRefOf(row.snap, a); err != nil {
					return
				}
				all = append(all, ref)
			}
		}
	})
	slices.SortFunc(all, func(a, b timeoff.AssignmentRef) int {
		return cmp.Or(cmp.Compare(a.Site, b.Site), cmp.Compare(a.From.String(), b.From.String()), cmp.Compare(a.ScheduledShiftId, b.ScheduledShiftId))
	})
	return all[:min(len(all), limit)], len(all), err
}

// assignmentRefOf names an assignment of a stored schedule: the schedule's key and the scheduled shift.
func assignmentRefOf(sc schedule.Snapshot, a schedule.AssignmentSnapshot) (timeoff.AssignmentRef, error) {
	from, err := shared.ParseLocalDate(sc.From)
	if err != nil {
		return timeoff.AssignmentRef{}, err
	}
	to, err := shared.ParseLocalDate(sc.To)
	if err != nil {
		return timeoff.AssignmentRef{}, err
	}
	return timeoff.AssignmentRef{Site: shared.SiteCode(sc.Site), From: from, To: to, ScheduledShiftId: shared.ScheduledShiftId(a.ScheduledShiftId)}, nil
}

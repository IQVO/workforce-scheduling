package memory

import (
	"context"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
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

package repocontract

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// schedKey is the schedule of a site over the days from..to.
func schedKey(t *testing.T, siteCode shared.SiteCode, from, to string) schedule.ScheduleKey {
	t.Helper()
	return schedule.ScheduleKey{Site: siteCode, From: localDate(t, from), To: localDate(t, to)}
}

// openSched is an empty draft of the site over the days from..to, opened at the instant every aggregate of the
// suite is built.
func openSched(t *testing.T, siteCode shared.SiteCode, from, to string) *schedule.WorkSchedule {
	t.Helper()
	s, err := schedule.Open(schedKey(t, siteCode, from, to), created)
	must(t, err)
	return s
}

// factOf is a shift as a roster reads it.
func factOf(sh *calendar.ScheduledShift) schedule.ShiftFact {
	w := sh.Window()
	return schedule.ShiftFact{
		Id: sh.Id(), Site: sh.Site(), Date: sh.Date(), Window: schedule.Window{Start: w.Start, End: w.End},
		Cancelled: sh.Status() == calendar.ShiftStatusCancelled,
	}
}

// seedShift declares a shift of the site with the code between the instants (RFC 3339, any offset), stores it
// (an assignment references it) and returns it as a roster reads it.
func seedShift(t *testing.T, e Env, n int, siteCode shared.SiteCode, code, start, end string) schedule.ShiftFact {
	t.Helper()
	sh := declaredAt(t, n, siteCode, code, start, end)
	must(t, e.Shifts.Save(context.Background(), sh, 0))
	return factOf(sh)
}

// assignTo assigns the associate to the shift of a schedule at the instant the suite is built, judged by no rule of
// the policy: the repository stores what the aggregate accepted.
func assignTo(t *testing.T, s *schedule.WorkSchedule, associate string, f schedule.ShiftFact, path shared.QualificationName) {
	t.Helper()
	who := shared.AssociateId(associate)
	facts := schedule.Facts{
		Shifts:     map[shared.ScheduledShiftId]schedule.ShiftFact{f.Id: f},
		Associates: map[shared.AssociateId]schedule.AssociateFact{who: {HomeSite: s.Key().Site, Qualifications: held(t, path)}},
	}
	must(t, s.Assign(schedule.Assignment{Associate: who, Shift: f.Id, IntendedPath: path}, facts, created))
}

// held is the qualification of the path, valid from the start of the year, the associate holds when assigned for it.
func held(t *testing.T, path shared.QualificationName) []profile.Qualification {
	t.Helper()
	if path == "" {
		return nil
	}
	return []profile.Qualification{{Name: path, ValidFrom: localDate(t, "2026-01-01")}}
}

func saveSched(t *testing.T, e Env, s *schedule.WorkSchedule) {
	t.Helper()
	must(t, e.Schedules.Save(context.Background(), s, 0))
}

// publishedAt publishes the schedule at the instant, judged by the shifts it holds.
func publishedAt(t *testing.T, s *schedule.WorkSchedule, facts schedule.Facts, at string) {
	t.Helper()
	must(t, s.Publish(facts, instant(t, at)))
}

// factsOf collects the shifts as facts, with every associate of the schedule based at its site.
func factsOf(s *schedule.WorkSchedule, shifts ...schedule.ShiftFact) schedule.Facts {
	f := schedule.Facts{Shifts: map[shared.ScheduledShiftId]schedule.ShiftFact{}, Associates: map[shared.AssociateId]schedule.AssociateFact{}}
	for _, sh := range shifts {
		f.Shifts[sh.Id] = sh
	}
	for _, e := range s.Entries() {
		f.Associates[e.Associate] = schedule.AssociateFact{HomeSite: s.Key().Site}
	}
	return f
}

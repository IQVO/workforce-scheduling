package proposal_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var now = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

const site shared.SiteCode = "WH1"

func day(t testing.TB, s string) shared.LocalDate {
	t.Helper()
	d, err := shared.ParseLocalDate(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func shiftID(n int) shared.ScheduledShiftId {
	return shared.ScheduledShiftId(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5d-%012x", n))
}

// world is a draft schedule of two weeks, Monday 2027-01-04 to Sunday 2027-01-17, with the facts a roster is judged by.
type world struct {
	t     testing.TB
	sc    *schedule.WorkSchedule
	facts schedule.Facts
	cands []shared.AssociateId
	gaps  []proposal.Gap
}

func newWorld(t testing.TB) *world {
	t.Helper()
	key := schedule.ScheduleKey{Site: site, From: day(t, "2027-01-04"), To: day(t, "2027-01-17")}
	sc, err := schedule.Open(key, now)
	if err != nil {
		t.Fatal(err)
	}
	return &world{t: t, sc: sc, facts: schedule.Facts{
		Shifts: map[shared.ScheduledShiftId]schedule.ShiftFact{}, Associates: map[shared.AssociateId]schedule.AssociateFact{},
		Rules: &rules.Rules{MaxShiftMinutes: 600, MinRestMinutes: 600, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 5, PublishNoticeDays: 0},
	}}
}

// shift adds a scheduled shift of the site on the day, from hour start to hour end UTC (end may pass midnight).
func (w *world) shift(n int, date string, startHour, endHour int) shared.ScheduledShiftId {
	w.t.Helper()
	d := day(w.t, date)
	base := time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC)
	id := shiftID(n)
	w.facts.Shifts[id] = schedule.ShiftFact{Id: id, Site: site, Date: d, Window: schedule.Window{Start: base.Add(time.Duration(startHour) * time.Hour), End: base.Add(time.Duration(endHour) * time.Hour)}}
	return id
}

// person adds an associate based at the site who holds the paths from 2026-01-01 on, and makes it a candidate.
func (w *world) person(id string, paths ...string) shared.AssociateId {
	w.t.Helper()
	a := shared.AssociateId(id)
	var quals []profile.Qualification
	for _, p := range paths {
		quals = append(quals, profile.Qualification{Name: shared.QualificationName(p), ValidFrom: day(w.t, "2026-01-01")})
	}
	w.facts.Associates[a] = schedule.AssociateFact{HomeSite: site, Qualifications: quals}
	w.cands = append(w.cands, a)
	return a
}

func (w *world) edit(a shared.AssociateId, f func(*schedule.AssociateFact)) {
	af := w.facts.Associates[a]
	f(&af)
	w.facts.Associates[a] = af
}

// gap asks for missing heads on the path of the shift.
func (w *world) gap(shift shared.ScheduledShiftId, path string, missing int) {
	w.gaps = append(w.gaps, proposal.Gap{Shift: shift, Path: shared.QualificationName(path), Missing: missing})
}

// existing puts an associate on a shift of the roster already, through the roster's own command.
func (w *world) existing(a shared.AssociateId, shift shared.ScheduledShiftId, path string) {
	w.t.Helper()
	err := w.sc.Assign(schedule.Assignment{Associate: a, Shift: shift, IntendedPath: shared.QualificationName(path)}, w.facts, now)
	if err != nil {
		w.t.Fatalf("existing assignment refused: %v", err)
	}
}

func (w *world) input() proposal.Input {
	return proposal.Input{
		Schedule: w.sc.Snapshot(), Facts: w.facts, From: w.sc.Key().From, To: w.sc.Key().To, Gaps: w.gaps, Candidates: w.cands,
		SiteHasAssociates: len(w.cands) > 0, Now: now,
	}
}

func (w *world) run() proposal.Output {
	w.t.Helper()
	out, err := proposal.Generate(context.Background(), w.input())
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

func ids(out proposal.Output) []string {
	var s []string
	for _, p := range out.Proposed {
		s = append(s, fmt.Sprintf("%s>%s/%s", p.Associate, p.Shift.String()[len(p.Shift.String())-3:], p.Path))
	}
	return s
}

var zeroTime time.Time

func window(y int, m time.Month, d, from, to int) schedule.Window {
	base := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return schedule.Window{Start: base.Add(time.Duration(from) * time.Hour), End: base.Add(time.Duration(to) * time.Hour)}
}

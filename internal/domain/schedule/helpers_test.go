package schedule_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// tb is the part of testing.TB that both *testing.T and *rapid.T provide.
type tb interface {
	Helper()
	Fatal(args ...any)
	Fatalf(format string, args ...any)
}

// t0 is the instant of the first command of a test: Monday 2026-12-21 09:00 UTC.
var t0 = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

const site shared.SiteCode = "WH1"

// periodTo is the last day of the period of key.
const periodTo = "2027-01-17"

func day(t tb, s string) shared.LocalDate {
	t.Helper()
	d, err := shared.ParseLocalDate(s)
	if err != nil {
		t.Fatalf("ParseLocalDate(%q): %v", s, err)
	}
	return d
}

// key is the four-week schedule of WH1 from Monday 2026-12-21 to Sunday 2027-01-17.
func key(t tb) schedule.ScheduleKey {
	t.Helper()
	return schedule.ScheduleKey{Site: site, From: day(t, "2026-12-21"), To: day(t, periodTo)}
}

func must(t tb, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// standard is the policy of the tests: 11 hours of rest, 40 hours a week, 5 days in a row, 7 days of notice.
func standard() *rules.Rules {
	return &rules.Rules{MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 5, PublishNoticeDays: 7}
}

// world is the facts of a test and the way to add to them.
type world struct {
	t     tb
	zone  *time.Location
	n     int
	key   schedule.ScheduleKey
	facts schedule.Facts
}

func newWorld(t tb) *world {
	return &world{t: t, zone: time.UTC, key: key(t), facts: schedule.Facts{
		Shifts: map[shared.ScheduledShiftId]schedule.ShiftFact{}, Associates: map[shared.AssociateId]schedule.AssociateFact{}, Rules: standard(),
	}}
}

// inZone makes the clock times of the next shifts local to the zone.
func (w *world) inZone(name string) *world {
	z, err := time.LoadLocation(name)
	if err != nil {
		w.t.Fatalf("LoadLocation(%q): %v", name, err)
	}
	w.zone = z
	return w
}

func id(n int) shared.ScheduledShiftId {
	return shared.ScheduledShiftId(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5d-%012x", n))
}

// shift adds a shift of the site that starts on the local date at start (HH:MM) and ends at end, on the
// next day when end is not after start.
func (w *world) shift(date, start, end string) shared.ScheduledShiftId {
	return w.shiftAt(site, date, start, end)
}

func (w *world) shiftAt(at shared.SiteCode, date, start, end string) shared.ScheduledShiftId {
	w.t.Helper()
	w.n++
	d := day(w.t, date)
	s := w.local(d, start)
	e := w.local(d, end)
	if !e.After(s) {
		e = w.local(d.AddDays(1), end)
	}
	w.facts.Shifts[id(w.n)] = schedule.ShiftFact{Id: id(w.n), Site: at, Date: d, Window: schedule.Window{Start: s, End: e}}
	return id(w.n)
}

func (w *world) local(d shared.LocalDate, clock string) time.Time {
	var h, m int
	if _, err := fmt.Sscanf(clock, "%d:%d", &h, &m); err != nil {
		w.t.Fatalf("clock %q: %v", clock, err)
	}
	return time.Date(d.Year, d.Month, d.Day, h, m, 0, 0, w.zone)
}

func (w *world) cancel(shift shared.ScheduledShiftId) {
	if f, ok := w.facts.Shifts[shift]; ok {
		f.Cancelled = true
		w.facts.Shifts[shift] = f
	}
}

// person gives the associate a profile based at WH1 with no qualification.
func (w *world) person(name string) shared.AssociateId {
	a := shared.AssociateId(name)
	w.facts.Associates[a] = schedule.AssociateFact{HomeSite: site}
	return a
}

func (w *world) edit(a shared.AssociateId, f func(*schedule.AssociateFact)) {
	af := w.facts.Associates[a]
	f(&af)
	w.facts.Associates[a] = af
}

func (w *world) qualify(a shared.AssociateId, name, from, until string) {
	q := profile.Qualification{Name: shared.QualificationName(name), ValidFrom: day(w.t, from)}
	if until != "" {
		q.ValidUntil = day(w.t, until)
	}
	w.edit(a, func(f *schedule.AssociateFact) { f.Qualifications = append(f.Qualifications, q) })
}

// elsewhere books the associate on a shift of another schedule.
func (w *world) elsewhere(a shared.AssociateId, date, start, end string) {
	w.t.Helper()
	other := w.shiftAt("WH2", date, start, end)
	f := w.facts.Shifts[other]
	delete(w.facts.Shifts, other)
	w.edit(a, func(af *schedule.AssociateFact) {
		af.Others = append(af.Others, schedule.Booking{Shift: other, Date: f.Date, Window: f.Window})
	})
}

func (w *world) open() *schedule.WorkSchedule {
	s, err := schedule.Open(w.key, t0)
	must(w.t, err)
	return s
}

func put(a shared.AssociateId, shift shared.ScheduledShiftId) schedule.Assignment {
	return schedule.Assignment{Associate: a, Shift: shift}
}

// published is a schedule with the assignments, published at t0.
func (w *world) published(as ...schedule.Assignment) *schedule.WorkSchedule {
	s := w.open()
	for _, a := range as {
		must(w.t, s.Assign(a, w.facts, t0))
	}
	must(w.t, s.Publish(w.facts, t0))
	s.PullEvents()
	return s
}

func assertErr(t *testing.T, got, want error) {
	t.Helper()
	if !isErr(got, want) {
		t.Fatalf("error = %v, want %v", got, want)
	}
}

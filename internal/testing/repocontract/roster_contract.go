package repocontract

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The roster reads the shifts of the calendar as facts: the site, the local day, the instants and whether the shift
// is cancelled. An id that is not stored is not in the answer; no id is an empty answer.
func rosterShifts(t *testing.T, e Env) {
	ctx := context.Background()
	night := seedShift(t, e, 1, "WH1", "NIGHT", "2026-12-21T22:00:00-03:00", "2026-12-22T06:00:00-03:00")
	day := seedShift(t, e, 2, "WH2", "DAY", "2026-12-23T08:00:00+05:30", "2026-12-23T16:00:00+05:30")
	got, err := e.Roster.Shifts(ctx, []shared.ScheduledShiftId{night.Id, day.Id, id(99)})
	must(t, err)
	if len(got) != 2 {
		t.Fatalf("Shifts = %v, want two", got)
	}
	for _, want := range []schedule.ShiftFact{night, day} {
		f := got[want.Id]
		if f.Id != want.Id || f.Site != want.Site || f.Date != want.Date || f.Cancelled || !f.Window.Start.Equal(want.Window.Start) || !f.Window.End.Equal(want.Window.End) {
			t.Fatalf("fact %+v, want %+v", f, want)
		}
	}
	if none, err := e.Roster.Shifts(ctx, nil); err != nil || len(none) != 0 {
		t.Fatalf("Shifts of nothing = %v, %v", none, err)
	}
	// The local day is the day the shift starts on in its own zone, not the UTC day: 22:00 at -03:00 is already the next UTC day.
	if got[night.Id].Date != localDate(t, "2026-12-21") || got[day.Id].Date != localDate(t, "2026-12-23") {
		t.Fatalf("days %v and %v", got[night.Id].Date, got[day.Id].Date)
	}
	cancelShift(t, e, night.Id)
	again, err := e.Roster.Shifts(ctx, []shared.ScheduledShiftId{night.Id, day.Id})
	must(t, err)
	if !again[night.Id].Cancelled || again[day.Id].Cancelled {
		t.Fatalf("after the cancel: %+v", again)
	}
}

// cancelShift cancels the stored shift, as the calendar does.
func cancelShift(t *testing.T, e Env, shift shared.ScheduledShiftId) {
	t.Helper()
	ctx := context.Background()
	sh, err := e.Shifts.GetForUpdate(ctx, shift)
	must(t, err)
	loaded := int64(sh.Version())
	must(t, sh.Cancel(created.Add(time.Hour), "WEATHER"))
	must(t, e.Shifts.Save(ctx, sh, loaded))
}

// The bookings of an associate are the assignments of every other schedule, of any site and status, whose shift starts
// on a day inside the range (both ends included): the schedule asked about is left out, another associate's are not
// mixed in, and an associate with none is missing from the answer.
func rosterBookings(t *testing.T, e Env) {
	ctx := context.Background()
	d20 := seedShift(t, e, 1, "WH2", "D20", "2026-12-20T08:00:00Z", "2026-12-20T16:00:00Z")
	d22 := seedShift(t, e, 2, "WH2", "D22", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	d24 := seedShift(t, e, 3, "WH2", "D24", "2026-12-24T12:00:00Z", "2026-12-24T20:00:00Z")
	own := seedShift(t, e, 4, "WH1", "OWN", "2026-12-23T08:00:00Z", "2026-12-23T16:00:00Z")
	night := seedShift(t, e, 5, "WH3", "NIGHT", "2026-12-23T22:00:00-03:00", "2026-12-24T06:00:00-03:00")
	other := openSched(t, "WH2", "2026-12-14", "2026-12-27")
	for _, a := range []struct {
		who string
		f   schedule.ShiftFact
	}{{"A1", d20}, {"A1", d22}, {"A1", d24}, {"A2", d22}} {
		assignTo(t, other, a.who, a.f, "")
	}
	saveSched(t, e, other)
	third := openSched(t, "WH3", "2026-12-14", "2026-12-27")
	assignTo(t, third, "A1", night, "")
	publishedAt(t, third, factsOf(third, night), "2026-12-02T08:00:00Z")
	saveSched(t, e, third)
	mine := openSched(t, "WH1", "2026-12-14", "2026-12-27")
	assignTo(t, mine, "A1", own, "")
	saveSched(t, e, mine)
	got, err := e.Roster.Bookings(ctx, []shared.AssociateId{"A1", "A3"}, localDate(t, "2026-12-22"), localDate(t, "2026-12-24"), mine.Key())
	must(t, err)
	if len(got) != 1 || len(got["A1"]) != 3 {
		t.Fatalf("Bookings = %+v, want three of A1 and nothing else", got)
	}
	seen := map[shared.ScheduledShiftId]schedule.Booking{}
	for _, b := range got["A1"] {
		seen[b.Shift] = b
	}
	for _, want := range []schedule.ShiftFact{d22, d24, night} {
		b, ok := seen[want.Id]
		if !ok || b.Date != want.Date || !b.Window.Start.Equal(want.Window.Start) || !b.Window.End.Equal(want.Window.End) {
			t.Fatalf("booking of %s = %+v, %v; want %+v", want.Id, b, ok, want)
		}
	}
	if _, ok := seen[d20.Id]; ok {
		t.Fatal("a booking before the range is returned")
	}
	if _, ok := seen[own.Id]; ok {
		t.Fatal("a booking of the schedule asked about is returned")
	}
	none, err := e.Roster.Bookings(ctx, nil, localDate(t, "2026-12-01"), localDate(t, "2027-01-31"), mine.Key())
	must(t, err)
	if len(none) != 0 {
		t.Fatalf("Bookings of nobody = %v", none)
	}
}

// Assignments on a cancelled shift are counted per schedule, a schedule with none is missing, and the count follows
// the calendar: it grows when another shift is cancelled.
func rosterCancelled(t *testing.T, e Env) {
	ctx := context.Background()
	s1 := seedShift(t, e, 1, "WH1", "S1", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	s2 := seedShift(t, e, 2, "WH1", "S2", "2026-12-23T08:00:00Z", "2026-12-23T16:00:00Z")
	a := openSched(t, "WH1", "2026-12-21", "2027-01-17")
	assignTo(t, a, "A1", s1, "")
	assignTo(t, a, "A2", s1, "")
	assignTo(t, a, "A1", s2, "")
	saveSched(t, e, a)
	b := openSched(t, "WH2", "2026-12-21", "2027-01-17")
	saveSched(t, e, b)
	keys := []schedule.ScheduleKey{a.Key(), b.Key(), schedKey(t, "WH9", "2026-12-21", "2027-01-17")}
	if got, err := e.Roster.CancelledAssignments(ctx, keys); err != nil || len(got) != 0 {
		t.Fatalf("before any cancel: %v, %v", got, err)
	}
	cancelShift(t, e, s1.Id)
	got, err := e.Roster.CancelledAssignments(ctx, keys)
	must(t, err)
	if len(got) != 1 || got[a.Key()] != 2 {
		t.Fatalf("after one cancel: %v, want two in the first schedule only", got)
	}
	cancelShift(t, e, s2.Id)
	if got, err := e.Roster.CancelledAssignments(ctx, keys); err != nil || got[a.Key()] != 3 {
		t.Fatalf("after two cancels: %v, %v", got, err)
	}
}

package repocontract

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

type fidelityCase struct {
	name, zone, date, start, end string
	crosses                      bool
	wantOffset                   int
}

// zoneCases are night shifts away from UTC: the local date of a shift is the date of its start in
// the offset it carries, so a store that returns UTC instants moves them to another day.
var zoneCases = []fidelityCase{
	{"Sao Paulo night, -03:00", "America/Sao_Paulo", "2026-12-21", "22:00", "06:00", true, -3 * 3600},
	{"Lisbon summer night, +01:00", "Europe/Lisbon", "2026-07-15", "22:00", "06:00", true, 3600},
	{"Lisbon winter early start, +00:00", "Europe/Lisbon", "2026-12-21", "00:30", "08:30", false, 0},
	{"Kolkata night, +05:30", "Asia/Kolkata", "2026-12-21", "23:00", "07:00", true, 5*3600 + 1800},
}

// A shift built from a pattern in a zone away from UTC comes back with the same instants and the
// same offsets, its breaks intact, by id, by natural key and in a listing.
func shiftFidelity(t *testing.T, e Env) {
	ctx := context.Background()
	for n, c := range zoneCases {
		p := newPattern(t, "Z"+string(rune('A'+n)), definition(t, c.zone, c.start, c.end, c.crosses))
		s := fromPattern(t, n+1, p, c.date)
		if got := offset(s.Window().Start); got != c.wantOffset {
			t.Fatalf("%s: the fixture starts at offset %d, want %d", c.name, got, c.wantOffset)
		}
		must(t, e.Shifts.Save(ctx, s, 0))
		byId, err := e.Shifts.Get(ctx, s.Id())
		must(t, err)
		byKey, err := e.Shifts.GetByNaturalKey(ctx, site, s.Date(), s.Code())
		must(t, err)
		listed := list(t, e, repository.ShiftFilter{Site: site, Code: s.Code(), Limit: 10})
		if len(listed) != 1 {
			t.Fatalf("%s: listing returned %d shifts", c.name, len(listed))
		}
		for _, got := range []*calendar.ScheduledShift{byId, byKey, listed[0]} {
			if diff := differences(got, s); diff != "" {
				t.Fatalf("%s: %s", c.name, diff)
			}
		}
	}
}

// A night shift over a daylight saving change starts and ends at different offsets; both survive.
// The fixture offsets are asserted before the save, so a changed zone database fails loudly
// instead of the case passing without testing anything.
func offsetChangesInsideAShift(t *testing.T, e Env) {
	ctx := context.Background()
	for n, c := range []struct {
		code, date, why string
		start, end      int
	}{
		{"SPRING", "2027-03-27", "Lisbon clocks go forward during the night", 0, 3600},
		{"AUTUMN", "2026-10-24", "Lisbon clocks go back during the night", 3600, 0},
	} {
		p := newPattern(t, c.code, definition(t, "Europe/Lisbon", "22:00", "06:00", true))
		s := fromPattern(t, n+1, p, c.date)
		if gotStart, gotEnd := offset(s.Window().Start), offset(s.Window().End); gotStart != c.start || gotEnd != c.end {
			t.Fatalf("%s: fixture offsets %d, %d, want %d, %d", c.why, gotStart, gotEnd, c.start, c.end)
		}
		must(t, e.Shifts.Save(ctx, s, 0))
		assertStored(t, e, s)
	}
}

// A rescheduled and a cancelled shift keep the offset of their zone through an update.
func shiftUpdateFidelity(t *testing.T, e Env) {
	ctx := context.Background()
	p := newPattern(t, "NIGHT", definition(t, "America/Sao_Paulo", "22:00", "06:00", true))
	s := fromPattern(t, 1, p, "2026-12-21")
	must(t, e.Shifts.Save(ctx, s, 0))
	w := calendar.Window{Start: instant(t, "2026-12-21T23:00:00-03:00"), End: instant(t, "2026-12-22T07:00:00-03:00")}
	must(t, s.Reschedule(created, w, nil))
	must(t, e.Shifts.Save(ctx, s, 1))
	assertStored(t, e, s)
	must(t, s.Cancel(created, "SITE_CLOSED"))
	must(t, e.Shifts.Save(ctx, s, 2))
	assertStored(t, e, s)
}

// A night shift across a daylight saving change keeps the two different offsets of its start and
// its end through the update of a cancel and of a reschedule, in both directions of the change.
func shiftUpdateAcrossDaylightSaving(t *testing.T, e Env) {
	ctx := context.Background()
	n := 0
	for _, c := range []struct {
		name, code, date, start, end string
		wantStart, wantEnd           int
	}{
		{"spring", "SP", "2027-03-27", "2027-03-27T22:00:00+00:00", "2027-03-28T06:00:00+01:00", 0, 3600},
		{"autumn", "AU", "2027-10-30", "2027-10-30T22:00:00+01:00", "2027-10-31T06:00:00+00:00", 3600, 0},
	} {
		for _, change := range []string{"cancel", "reschedule"} {
			n++
			w := calendar.Window{Start: instant(t, c.start), End: instant(t, c.end)}
			if offset(w.Start) != c.wantStart || offset(w.End) != c.wantEnd {
				t.Fatalf("%s: the fixture offsets are %d, %d, want %d, %d", c.name, offset(w.Start), offset(w.End), c.wantStart, c.wantEnd)
			}
			s, err := calendar.DeclareShift(created, id(n), site, localDate(t, c.date), shiftCode(t, c.code+change[:3]), w, nil)
			must(t, err)
			must(t, e.Shifts.Save(ctx, s, 0))
			loaded, err := e.Shifts.GetForUpdate(ctx, s.Id())
			must(t, err)
			if change == "cancel" {
				must(t, loaded.Cancel(created, "SITE_CLOSED"))
			} else {
				later := calendar.Window{Start: w.Start.Add(30 * time.Minute), End: w.End.Add(30 * time.Minute)}
				must(t, loaded.Reschedule(created, later, nil))
			}
			must(t, e.Shifts.Save(ctx, loaded, 1))
			assertStored(t, e, loaded)
		}
	}
}

func assertStored(t *testing.T, e Env, want *calendar.ScheduledShift) {
	t.Helper()
	got, err := e.Shifts.Get(context.Background(), want.Id())
	must(t, err)
	if diff := differences(got, want); diff != "" {
		t.Fatalf("stored shift differs: %s", diff)
	}
}

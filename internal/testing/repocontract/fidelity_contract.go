package repocontract

import (
	"context"
	"testing"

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

func assertStored(t *testing.T, e Env, want *calendar.ScheduledShift) {
	t.Helper()
	got, err := e.Shifts.Get(context.Background(), want.Id())
	must(t, err)
	if diff := differences(got, want); diff != "" {
		t.Fatalf("stored shift differs: %s", diff)
	}
}

package calendar_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// transitionDates are local dates on which a zone's clock changes or skips a day, so a draw lands on
// them often; "2026-06-15" is an ordinary day.
var transitionDates = map[string][]string{
	"Europe/Lisbon":       {"2026-03-29", "2026-10-25", "2026-06-15"},
	"America/New_York":    {"2026-03-08", "2026-11-01", "2026-06-15"},
	"America/Sao_Paulo":   {"2018-11-04", "2019-02-17", "2026-06-15"},
	"Australia/Lord_Howe": {"2026-04-05", "2026-10-04", "2026-06-15"},
	"Pacific/Auckland":    {"2026-04-05", "2026-09-27", "2026-06-15"},
	"Pacific/Apia":        {"2011-12-30", "2011-09-24", "2026-06-15"},
	"Asia/Kolkata":        {"2026-06-15"},
	"UTC":                 {"2026-06-15"},
}

// wallInstants lists, earliest first, the instants at which the zone's wall clock shows the
// local time on the date: none when the time is skipped, two when it is repeated. It tries every
// offset in force within 30 hours either side, which is independent of how Occurrence finds them.
func wallInstants(loc *time.Location, date shared.LocalDate, at shared.TimeOfDay) []time.Time {
	wall := time.Date(date.Year, date.Month, date.Day, at.Hour, at.Minute, 0, 0, time.UTC)
	var found []time.Time
	for k := -60; k <= 60; k++ {
		_, offset := wall.Add(time.Duration(k) * 30 * time.Minute).In(loc).Zone()
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		y, m, d := candidate.In(loc).Date()
		shown := candidate.In(loc)
		shows := y == date.Year && m == date.Month && d == date.Day && shown.Hour() == at.Hour && shown.Minute() == at.Minute
		if shows && !slices.ContainsFunc(found, candidate.Equal) {
			found = append(found, candidate)
		}
	}
	slices.SortFunc(found, func(a, b time.Time) int { return a.Compare(b) })
	return found
}

func TestPropOccurrenceKeepsTheLocalClockTimes(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := propPattern(t)
		loc, _ := time.LoadLocation(p.Zone())
		anchor, err := shared.ParseLocalDate(rapid.SampledFrom(transitionDates[p.Zone()]).Draw(t, "anchor"))
		if err != nil {
			t.Fatal(err)
		}
		from := anchor.AddDays(-rapid.IntRange(0, 3).Draw(t, "daysBefore"))
		for i := 0; i < 6; i++ {
			checkOccurrenceOn(t, p, loc, from.AddDays(i))
		}
	})
}

// checkOccurrenceOn asserts the exact answer for one date. A weekday the pattern does not run is
// ErrPatternDoesNotRun. A start or end wall-clock time the zone never shows is ErrInvalidWindow. A
// wall-clock time shown twice resolves to its first instant. A real length outside 30 minutes..16
// hours is ErrInvalidWindow. Anything else is the window between the two instants.
func checkOccurrenceOn(t *rapid.T, p *calendar.ShiftPattern, loc *time.Location, date shared.LocalDate) {
	w, err := p.Occurrence(date)
	if !p.RunsOn(date) {
		if !errors.Is(err, calendar.ErrPatternDoesNotRun) {
			t.Fatalf("%v: error = %v, want ErrPatternDoesNotRun", date, err)
		}
		return
	}
	endDate := date
	if p.CrossesMidnight() {
		endDate = date.AddDays(1)
	}
	starts, ends := wallInstants(loc, date, p.Start()), wallInstants(loc, endDate, p.End())
	if len(starts) == 0 || len(ends) == 0 {
		assertRefused(t, date, err, "a wall-clock time the zone never shows")
		return
	}
	real := ends[0].Sub(starts[0])
	if real < calendar.MinShiftMinutes*time.Minute || real > calendar.MaxShiftMinutes*time.Minute {
		assertRefused(t, date, err, "a real length of "+real.String())
		return
	}
	if err != nil {
		t.Fatalf("%v: error = %v, want the window %v to %v", date, err, starts[0], ends[0])
	}
	if !w.Start.Equal(starts[0]) || !w.End.Equal(ends[0]) {
		t.Fatalf("%v: window %v to %v, want the first occurrences %v to %v", date, w.Start, w.End, starts[0], ends[0])
	}
	if w.Start.Location().String() != p.Zone() || w.End.Location().String() != p.Zone() {
		t.Fatalf("%v: window zones %v %v, want %v", date, w.Start.Location(), w.End.Location(), p.Zone())
	}
	back, perr := time.Parse(time.RFC3339, w.Start.Format(time.RFC3339))
	if perr != nil || !back.Equal(w.Start) {
		t.Fatalf("%v: RFC 3339 of the start does not round trip: %v %v", date, back, perr)
	}
}

func assertRefused(t *rapid.T, date shared.LocalDate, err error, why string) {
	t.Helper()
	if !errors.Is(err, calendar.ErrInvalidWindow) {
		t.Fatalf("%v: error = %v, want ErrInvalidWindow for %s", date, err, why)
	}
}

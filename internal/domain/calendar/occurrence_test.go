package calendar_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// everyDay runs a pattern on all seven weekdays so DST dates are never filtered out.
func everyDay(t testing.TB, zone, start, end string, crosses bool) *calendar.ShiftPattern {
	t.Helper()
	def := calendar.PatternDefinition{
		Name: "Test", Zone: zone, Start: tod(t, start), End: tod(t, end), CrossesMidnight: crosses,
		Weekdays: []time.Weekday{time.Sunday, time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday},
	}
	return newPattern(t, "S1", def)
}

type occurrenceCase struct {
	name       string
	zone       string
	start, end string
	crosses    bool
	date       string
	wantStart  string
	wantEnd    string
}

func checkOccurrences(t *testing.T, cases []occurrenceCase) {
	t.Helper()
	for _, c := range cases {
		w, err := everyDay(t, c.zone, c.start, c.end, c.crosses).Occurrence(day(t, c.date))
		if err != nil {
			t.Errorf("%s: Occurrence error = %v", c.name, err)
			continue
		}
		if got := w.Start.Format(time.RFC3339); got != c.wantStart {
			t.Errorf("%s: start = %s, want %s", c.name, got, c.wantStart)
		}
		if got := w.End.Format(time.RFC3339); got != c.wantEnd {
			t.Errorf("%s: end = %s, want %s", c.name, got, c.wantEnd)
		}
		if loc := w.Start.Location().String(); loc != c.zone {
			t.Errorf("%s: start zone = %s, want %s", c.name, loc, c.zone)
		}
	}
}

func TestOccurrenceInLisbonAroundTheDSTChanges(t *testing.T) {
	checkOccurrences(t, []occurrenceCase{
		{"day shift the day before spring forward", "Europe/Lisbon", "06:00", "14:00", false, "2026-03-28", "2026-03-28T06:00:00Z", "2026-03-28T14:00:00Z"},
		{"day shift on the spring forward day", "Europe/Lisbon", "06:00", "14:00", false, "2026-03-29", "2026-03-29T06:00:00+01:00", "2026-03-29T14:00:00+01:00"},
		{"night shift into the spring forward day", "Europe/Lisbon", "22:00", "06:00", true, "2026-03-28", "2026-03-28T22:00:00Z", "2026-03-29T06:00:00+01:00"},
		{"night shift out of the spring forward day", "Europe/Lisbon", "22:00", "06:00", true, "2026-03-29", "2026-03-29T22:00:00+01:00", "2026-03-30T06:00:00+01:00"},
		{"shift across the skipped hour keeps its clock times", "Europe/Lisbon", "00:30", "02:30", false, "2026-03-29", "2026-03-29T00:30:00Z", "2026-03-29T02:30:00+01:00"},
		{"shift ending exactly where the skipped hour ends", "Europe/Lisbon", "00:30", "02:00", false, "2026-03-29", "2026-03-29T00:30:00Z", "2026-03-29T02:00:00+01:00"},
		{"day shift the day before fall back", "Europe/Lisbon", "06:00", "14:00", false, "2026-10-24", "2026-10-24T06:00:00+01:00", "2026-10-24T14:00:00+01:00"},
		{"day shift on the fall back day", "Europe/Lisbon", "06:00", "14:00", false, "2026-10-25", "2026-10-25T06:00:00Z", "2026-10-25T14:00:00Z"},
		{"night shift across the fall back", "Europe/Lisbon", "22:00", "06:00", true, "2026-10-24", "2026-10-24T22:00:00+01:00", "2026-10-25T06:00:00Z"},
		{"end in the repeated hour is the first occurrence", "Europe/Lisbon", "22:00", "01:30", true, "2026-10-24", "2026-10-24T22:00:00+01:00", "2026-10-25T01:30:00+01:00"},
		{"start and end in the repeated hour", "Europe/Lisbon", "01:00", "01:45", false, "2026-10-25", "2026-10-25T01:00:00+01:00", "2026-10-25T01:45:00+01:00"},
		{"end just after the repeated hour", "Europe/Lisbon", "00:30", "02:00", false, "2026-10-25", "2026-10-25T00:30:00+01:00", "2026-10-25T02:00:00Z"},
	})
}

func TestOccurrenceInNewYorkAroundTheDSTChanges(t *testing.T) {
	checkOccurrences(t, []occurrenceCase{
		{"day shift on the spring forward day", "America/New_York", "06:00", "14:00", false, "2026-03-08", "2026-03-08T06:00:00-04:00", "2026-03-08T14:00:00-04:00"},
		{"day shift the day before", "America/New_York", "06:00", "14:00", false, "2026-03-07", "2026-03-07T06:00:00-05:00", "2026-03-07T14:00:00-05:00"},
		{"night shift across the spring forward", "America/New_York", "22:00", "06:00", true, "2026-03-07", "2026-03-07T22:00:00-05:00", "2026-03-08T06:00:00-04:00"},
		{"shift across the skipped hour", "America/New_York", "01:30", "03:30", false, "2026-03-08", "2026-03-08T01:30:00-05:00", "2026-03-08T03:30:00-04:00"},
		{"day shift on the fall back day", "America/New_York", "06:00", "14:00", false, "2026-11-01", "2026-11-01T06:00:00-05:00", "2026-11-01T14:00:00-05:00"},
		{"night shift across the fall back", "America/New_York", "22:00", "06:00", true, "2026-10-31", "2026-10-31T22:00:00-04:00", "2026-11-01T06:00:00-05:00"},
		{"end in the repeated hour is the first occurrence", "America/New_York", "22:00", "01:30", true, "2026-10-31", "2026-10-31T22:00:00-04:00", "2026-11-01T01:30:00-04:00"},
		{"start in the repeated hour is the first occurrence", "America/New_York", "01:30", "05:30", false, "2026-11-01", "2026-11-01T01:30:00-04:00", "2026-11-01T05:30:00-05:00"},
	})
}

func TestOccurrenceRefusesAWallClockTimeThatDoesNotExist(t *testing.T) {
	cases := []struct {
		name       string
		zone       string
		start, end string
		crosses    bool
		date       string
	}{
		{"start inside the skipped hour", "Europe/Lisbon", "01:30", "04:00", false, "2026-03-29"},
		{"start at the first skipped minute", "Europe/Lisbon", "01:00", "04:00", false, "2026-03-29"},
		{"end inside the skipped hour", "Europe/Lisbon", "00:30", "01:30", false, "2026-03-29"},
		{"end of a night shift inside the skipped hour", "Europe/Lisbon", "22:00", "01:30", true, "2026-03-28"},
		{"New York start inside the skipped hour", "America/New_York", "02:30", "08:00", false, "2026-03-08"},
		{"New York end inside the skipped hour", "America/New_York", "22:00", "02:15", true, "2026-03-07"},
	}
	for _, c := range cases {
		_, err := everyDay(t, c.zone, c.start, c.end, c.crosses).Occurrence(day(t, c.date))
		if !errors.Is(err, calendar.ErrInvalidWindow) {
			t.Errorf("%s: error = %v, want ErrInvalidWindow", c.name, err)
		}
	}
}

func TestOccurrenceChecksTheRealLengthAfterADSTChange(t *testing.T) {
	// 00:45-02:00 is 75 minutes on the clock but 15 on Lisbon's spring forward day.
	short := everyDay(t, "Europe/Lisbon", "00:45", "02:00", false)
	if _, err := short.Occurrence(day(t, "2026-03-29")); !errors.Is(err, calendar.ErrInvalidWindow) {
		t.Errorf("real length 15 minutes: error = %v", err)
	}
	if w, err := short.Occurrence(day(t, "2026-03-28")); err != nil || w.End.Sub(w.Start) != 75*time.Minute {
		t.Errorf("the day before keeps 75 minutes: %v %v", w, err)
	}
	// 00:30-02:00 is exactly 30 real minutes on that day: the lower bound holds.
	edge := everyDay(t, "Europe/Lisbon", "00:30", "02:00", false)
	if w, err := edge.Occurrence(day(t, "2026-03-29")); err != nil || w.End.Sub(w.Start) != 30*time.Minute {
		t.Errorf("real length 30 minutes: %v %v", w, err)
	}
	// 05:00-21:00 is 960 minutes and stays 960 on the repeated-hour day, which has its extra hour before 05:00 only for night shifts.
	long := everyDay(t, "Europe/Lisbon", "05:00", "21:00", false)
	if w, err := long.Occurrence(day(t, "2026-10-25")); err != nil || w.End.Sub(w.Start) != 960*time.Minute {
		t.Errorf("a day shift after the repeated hour keeps 960 minutes: %v %v", w, err)
	}
	over := everyDay(t, "Europe/Lisbon", "14:00", "06:00", true)
	if _, err := over.Occurrence(day(t, "2026-10-24")); !errors.Is(err, calendar.ErrInvalidWindow) {
		t.Errorf("real length 17 hours: error = %v", err)
	}
	if w, err := over.Occurrence(day(t, "2026-10-23")); err != nil || w.End.Sub(w.Start) != 16*time.Hour {
		t.Errorf("a plain day keeps 16 hours: %v %v", w, err)
	}
}

func TestOccurrenceRefusals(t *testing.T) {
	p := newPattern(t, "S1", dayDef(t))
	if _, err := p.Occurrence(day(t, "2026-12-20")); !errors.Is(err, calendar.ErrPatternDoesNotRun) { // a Sunday
		t.Errorf("a weekday outside the set: %v", err)
	}
	if _, err := p.Occurrence(shared.LocalDate{}); !errors.Is(err, shared.ErrInvalidLocalDate) {
		t.Errorf("an invalid date: %v", err)
	}
	if w, err := p.Occurrence(day(t, "2026-12-21")); err != nil || w.Start.Format(time.RFC3339) != "2026-12-21T06:00:00Z" {
		t.Errorf("a Monday: %v %v", w, err)
	}
	if calendar.ErrPatternDoesNotRun.Error() != "shift pattern does not run on that date" {
		t.Errorf("message = %q", calendar.ErrPatternDoesNotRun)
	}
}

func TestRunsOn(t *testing.T) {
	p := newPattern(t, "S1", dayDef(t))
	for date, want := range map[string]bool{
		"2026-12-20": false, "2026-12-21": true, "2026-12-25": true, "2026-12-26": false, "2026-12-27": false, "2026-12-28": true,
	} {
		if got := p.RunsOn(day(t, date)); got != want {
			t.Errorf("RunsOn(%s) = %v, want %v", date, got, want)
		}
	}
}

func TestDatesBetween(t *testing.T) {
	p := newPattern(t, "S1", dayDef(t))
	got, err := p.DatesBetween(day(t, "2026-12-19"), day(t, "2026-12-29"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"2026-12-21", "2026-12-22", "2026-12-23", "2026-12-24", "2026-12-25", "2026-12-28", "2026-12-29"}
	if len(got) != len(want) {
		t.Fatalf("dates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("dates[%d] = %v, want %v", i, got[i], want[i])
		}
	}
	one, err := p.DatesBetween(day(t, "2026-12-21"), day(t, "2026-12-21"))
	if err != nil || len(one) != 1 || one[0].String() != "2026-12-21" {
		t.Errorf("a single-day range on a running day: %v %v", one, err)
	}
	none, err := p.DatesBetween(day(t, "2026-12-26"), day(t, "2026-12-27"))
	if err != nil || len(none) != 0 {
		t.Errorf("a weekend: %v %v", none, err)
	}
}

func TestDatesBetweenRangeLimits(t *testing.T) {
	p := newPattern(t, "S1", dayDef(t))
	from := day(t, "2026-12-01")
	if _, err := p.DatesBetween(from, from.AddDays(91)); err != nil { // 92 days
		t.Errorf("a range of 92 days: %v", err)
	}
	if _, err := p.DatesBetween(from, from.AddDays(92)); !errors.Is(err, calendar.ErrInvalidRange) { // 93 days
		t.Errorf("a range of 93 days: %v", err)
	}
	if _, err := p.DatesBetween(from, from.AddDays(-1)); !errors.Is(err, calendar.ErrInvalidRange) {
		t.Errorf("to before from: %v", err)
	}
	if _, err := p.DatesBetween(shared.LocalDate{}, from); !errors.Is(err, calendar.ErrInvalidRange) {
		t.Errorf("an invalid from: %v", err)
	}
	if _, err := p.DatesBetween(from, shared.LocalDate{}); !errors.Is(err, calendar.ErrInvalidRange) {
		t.Errorf("an invalid to: %v", err)
	}
	want := "date range must not end before it starts and spans at most 92 days"
	if calendar.ErrInvalidRange.Error() != want {
		t.Errorf("message = %q", calendar.ErrInvalidRange)
	}
}

// A day that does not exist (30 February) next to a real one is refused, not expanded.
func TestDatesBetweenRefusesAnImpossibleDay(t *testing.T) {
	p := newPattern(t, "S1", dayDef(t))
	if _, err := p.DatesBetween(shared.LocalDate{Year: 2026, Month: time.February, Day: 30}, day(t, "2026-03-05")); !errors.Is(err, calendar.ErrInvalidRange) {
		t.Errorf("an impossible from: %v", err)
	}
	if _, err := p.DatesBetween(day(t, "2026-02-20"), shared.LocalDate{Year: 2026, Month: time.February, Day: 31}); !errors.Is(err, calendar.ErrInvalidRange) {
		t.Errorf("an impossible to: %v", err)
	}
}

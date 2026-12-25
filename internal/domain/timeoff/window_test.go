package timeoff_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

func TestInstantWindowBoundaries(t *testing.T) {
	start := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	plus := start.Add
	day := 24 * time.Hour
	tests := []struct {
		name string
		s, e time.Time
		ok   bool
	}{
		{"one minute is the shortest", start, plus(time.Minute), true},
		{"empty", start, start, false},
		{"ends before it starts", start, plus(-time.Minute), false},
		{"366 days exactly", start, plus(366 * day), true},
		{"366 days and a minute", start, plus(366*day + time.Minute), false},
		{"365 days", start, plus(365 * day), true},
		{"seconds in the start", start.Add(time.Second), plus(time.Hour), false},
		{"seconds in the end", start, plus(time.Hour + time.Second), false},
		{"nanoseconds", start, plus(time.Hour + time.Nanosecond), false},
		{"an offset is the same instant", start.In(time.FixedZone("x", 3*3600)), plus(time.Hour).In(time.FixedZone("y", -5*3600)), true},
		{"before the year 2000", time.Date(1999, 12, 31, 0, 0, 0, 0, time.UTC), time.Date(2000, 1, 2, 0, 0, 0, 0, time.UTC), false},
		{"year 2000 is the first", time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2000, 1, 2, 0, 0, 0, 0, time.UTC), true},
		{"year 2100 is the last", time.Date(2100, 12, 30, 0, 0, 0, 0, time.UTC), time.Date(2100, 12, 31, 0, 0, 0, 0, time.UTC), true},
		{"after the year 2100", time.Date(2100, 12, 31, 0, 0, 0, 0, time.UTC), time.Date(2101, 1, 1, 0, 0, 0, 0, time.UTC), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, err := timeoff.InstantWindow(tc.s, tc.e)
			if tc.ok != (err == nil) || (err != nil && !errors.Is(err, timeoff.ErrInvalidWindow)) {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
			if tc.ok && (w.Start.Location() != time.UTC || !w.Start.Equal(tc.s)) {
				t.Fatalf("window = %v, want the start as a UTC instant", w)
			}
		})
	}
}

func TestWindowsAreHalfOpen(t *testing.T) {
	a := mustWindow(t, t0.Truncate(time.Hour), t0.Truncate(time.Hour).Add(2*time.Hour))
	tests := []struct {
		name string
		o    timeoff.Window
		want bool
	}{
		{"the next one starts when this ends", timeoff.Window{Start: a.End, End: a.End.Add(time.Hour)}, false},
		{"the one before ends when this starts", timeoff.Window{Start: a.Start.Add(-time.Hour), End: a.Start}, false},
		{"one minute of overlap at the end", timeoff.Window{Start: a.End.Add(-time.Minute), End: a.End.Add(time.Hour)}, true},
		{"one minute of overlap at the start", timeoff.Window{Start: a.Start.Add(-time.Hour), End: a.Start.Add(time.Minute)}, true},
		{"inside", timeoff.Window{Start: a.Start.Add(time.Minute), End: a.End.Add(-time.Minute)}, true},
		{"around", timeoff.Window{Start: a.Start.Add(-time.Hour), End: a.End.Add(time.Hour)}, true},
		{"the same", a, true},
	}
	for _, tc := range tests {
		if got := a.Overlaps(tc.o); got != tc.want || tc.o.Overlaps(a) != tc.want {
			t.Errorf("%s: overlaps = %v, want %v (and symmetric)", tc.name, got, tc.want)
		}
	}
	if a.Minutes() != 120 {
		t.Fatalf("minutes = %d", a.Minutes())
	}
}

func TestDateWindow(t *testing.T) {
	tests := []struct {
		name     string
		zone     string
		from, to shared.LocalDate
		start    string
		end      string
		err      error
	}{
		{"a day in UTC, end excluded", "UTC", date(2026, 12, 7), date(2026, 12, 7), "2026-12-07T00:00:00Z", "2026-12-08T00:00:00Z", nil},
		{"two days in Lisbon in winter", "Europe/Lisbon", date(2026, 12, 7), date(2026, 12, 8), "2026-12-07T00:00:00Z", "2026-12-09T00:00:00Z", nil},
		{"a day in Sao Paulo", "America/Sao_Paulo", date(2026, 12, 7), date(2026, 12, 7), "2026-12-07T03:00:00Z", "2026-12-08T03:00:00Z", nil},
		{"the day the clocks go forward is 23 hours", "Europe/Lisbon", date(2026, 3, 29), date(2026, 3, 29), "2026-03-29T00:00:00Z", "2026-03-29T23:00:00Z", nil},
		{"the day the clocks go back is 25 hours", "Europe/Lisbon", date(2026, 10, 25), date(2026, 10, 25), "2026-10-24T23:00:00Z", "2026-10-26T00:00:00Z", nil},
		{"a window of days across the change keeps both midnights", "America/New_York", date(2026, 3, 7), date(2026, 3, 9), "2026-03-07T05:00:00Z", "2026-03-10T04:00:00Z", nil},
		{"the end of the year", "UTC", date(2026, 12, 31), date(2026, 12, 31), "2026-12-31T00:00:00Z", "2027-01-01T00:00:00Z", nil},
		{"the last day before the first", "UTC", date(2026, 12, 8), date(2026, 12, 7), "", "", timeoff.ErrInvalidWindow},
		{"midnight does not exist at the start", "Asia/Beirut", date(2026, 3, 29), date(2026, 3, 30), "", "", timeoff.ErrInvalidWindow},
		{"midnight does not exist at the end", "Asia/Beirut", date(2026, 3, 27), date(2026, 3, 28), "", "", timeoff.ErrInvalidWindow},
		{"a repeated hour before midnight makes the day 25 hours", "America/Santiago", date(2026, 4, 4), date(2026, 4, 4), "2026-04-04T03:00:00Z", "2026-04-05T04:00:00Z", nil},
		{"a zone that is not one", "Europe/Lisboa", date(2026, 12, 7), date(2026, 12, 7), "", "", calendar.ErrInvalidZone},
		{"a legacy zone", "EST", date(2026, 12, 7), date(2026, 12, 7), "", "", calendar.ErrInvalidZone},
		{"a date that is not a day", "UTC", date(2026, 2, 30), date(2026, 3, 1), "", "", shared.ErrInvalidLocalDate},
		{"the end is not a day", "UTC", date(2026, 2, 1), date(2026, 2, 30), "", "", shared.ErrInvalidLocalDate},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, err := timeoff.DateWindow(tc.zone, tc.from, tc.to)
			if !errors.Is(err, tc.err) || (tc.err == nil && err != nil) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			if tc.err == nil && (w.Start.Format(time.RFC3339) != tc.start || w.End.Format(time.RFC3339) != tc.end) {
				t.Fatalf("window = %s..%s, want %s..%s", w.Start.Format(time.RFC3339), w.End.Format(time.RFC3339), tc.start, tc.end)
			}
		})
	}
}

func TestDateWindowIsAtMost366Days(t *testing.T) {
	// 2026-01-01 to 2026-12-31 is 365 local days; the leap year of 2028 holds 366.
	tests := []struct {
		name     string
		zone     string
		from, to shared.LocalDate
		days     int
		err      error
	}{
		{"365 days", "UTC", date(2027, 1, 1), date(2027, 12, 31), 365, nil},
		{"366 days", "UTC", date(2028, 1, 1), date(2028, 12, 31), 366, nil},
		{"367 days", "UTC", date(2028, 1, 1), date(2029, 1, 1), 367, timeoff.ErrInvalidWindow},
		{"366 days that last an hour more across two clocks going back and one going forward", "Europe/Lisbon", date(2027, 10, 31), date(2028, 10, 30), 366, nil},
		{"367 days in Lisbon", "Europe/Lisbon", date(2027, 10, 31), date(2028, 10, 31), 367, timeoff.ErrInvalidWindow},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.from.DaysUntil(tc.to) + 1; got != tc.days {
				t.Fatalf("fixture has %d days, not %d", got, tc.days)
			}
			w, err := timeoff.DateWindow(tc.zone, tc.from, tc.to)
			if !errors.Is(err, tc.err) || (tc.err == nil && err != nil) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			if err == nil && w.Minutes() > timeoff.MaxElapsedMinutes {
				t.Fatalf("window of %d minutes is over the bound of the aggregate", w.Minutes())
			}
		})
	}
	// The longest 366 local days last: the aggregate takes it, though it is an hour over 366 times 24 hours.
	long, err := timeoff.DateWindow("Europe/Lisbon", date(2027, 10, 31), date(2028, 10, 30))
	if err != nil || long.Minutes() != timeoff.MaxElapsedMinutes {
		t.Fatalf("window = %d minutes, %v; want %d", long.Minutes(), err, timeoff.MaxElapsedMinutes)
	}
	if _, err := timeoff.Submit(id1, "WH1", "a", long, timeoff.ReasonOther, t0); err != nil {
		t.Fatalf("a window of 366 local days across a clock change must be accepted: %v", err)
	}
}

func TestTheBoundsAreWhatTheDocumentsSay(t *testing.T) {
	if timeoff.MaxWindowMinutes != timeoff.MaxWindowDays*24*60 || timeoff.MaxElapsedMinutes != timeoff.MaxWindowMinutes+60 {
		t.Fatalf("bounds: %d days, %d minutes, %d elapsed", timeoff.MaxWindowDays, timeoff.MaxWindowMinutes, timeoff.MaxElapsedMinutes)
	}
}

// A midnight that does not exist is its own refusal, still an invalid window; a day that has one is not refused for it.
func TestAMidnightThatDoesNotExistIsItsOwnRefusal(t *testing.T) {
	_, err := timeoff.DateWindow("Asia/Beirut", date(2026, 3, 29), date(2026, 3, 30))
	if !errors.Is(err, timeoff.ErrNoMidnight) || !errors.Is(err, timeoff.ErrInvalidWindow) {
		t.Fatalf("start: err = %v", err)
	}
	_, err = timeoff.DateWindow("Asia/Beirut", date(2026, 3, 27), date(2026, 3, 28))
	if !errors.Is(err, timeoff.ErrNoMidnight) {
		t.Fatalf("end: err = %v", err)
	}
	if _, err = timeoff.DateWindow("UTC", date(2026, 12, 8), date(2026, 12, 7)); errors.Is(err, timeoff.ErrNoMidnight) || !errors.Is(err, timeoff.ErrInvalidWindow) {
		t.Fatalf("backwards: err = %v", err)
	}
}

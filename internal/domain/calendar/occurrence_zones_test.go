package calendar_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// A 30 minute clock change (Lord Howe): the minute of a wall-clock time matters when telling an existing
// time from a skipped one, and a repeated half hour resolves to its first occurrence.
func TestOccurrenceInLordHoweAroundTheThirtyMinuteChange(t *testing.T) {
	checkOccurrences(t, []occurrenceCase{
		// 2026-10-04 02:00 +10:30 becomes 02:30 +11:00.
		{"shift across the half hour jump", "Australia/Lord_Howe", "01:00", "02:30", false, "2026-10-04", "2026-10-04T01:00:00+10:30", "2026-10-04T02:30:00+11:00"},
		// 2026-04-05 02:00 +11:00 becomes 01:30 +10:30: 01:30..01:59 shows twice.
		{"start in the repeated half hour is the first occurrence", "Australia/Lord_Howe", "01:45", "05:00", false, "2026-04-05", "2026-04-05T01:45:00+11:00", "2026-04-05T05:00:00+10:30"},
		{"end in the repeated half hour is the first occurrence", "Australia/Lord_Howe", "22:00", "01:45", true, "2026-04-04", "2026-04-04T22:00:00+11:00", "2026-04-05T01:45:00+11:00"},
	})
	for _, c := range []struct {
		name       string
		start, end string
		date       string
	}{
		{"start 02:15 does not exist", "02:15", "08:00", "2026-10-04"},
		{"end 02:15 does not exist", "00:30", "02:15", "2026-10-04"},
		{"start 02:00 does not exist", "02:00", "08:00", "2026-10-04"},
		{"start 02:29 does not exist", "02:29", "08:00", "2026-10-04"},
	} {
		if _, err := everyDay(t, "Australia/Lord_Howe", c.start, c.end, false).Occurrence(day(t, c.date)); !errors.Is(err, calendar.ErrInvalidWindow) {
			t.Errorf("%s: error = %v, want ErrInvalidWindow", c.name, err)
		}
	}
	if w, err := everyDay(t, "Australia/Lord_Howe", "02:30", "08:00", false).Occurrence(day(t, "2026-10-04")); err != nil || w.Start.Format(time.RFC3339) != "2026-10-04T02:30:00+11:00" {
		t.Errorf("the first existing minute after the jump: %v %v", w, err)
	}
}

// A zone more than 12 hours ahead of UTC (Auckland, +13 then +12): the repeated hour still resolves to its first
// occurrence and the skipped hour is refused.
func TestOccurrenceInAucklandRepeatedHourIsTheFirstOccurrence(t *testing.T) {
	checkOccurrences(t, []occurrenceCase{
		{"start in the repeated hour", "Pacific/Auckland", "02:30", "08:30", false, "2026-04-05", "2026-04-05T02:30:00+13:00", "2026-04-05T08:30:00+12:00"},
		{"end in the repeated hour", "Pacific/Auckland", "20:00", "02:30", true, "2026-04-04", "2026-04-04T20:00:00+13:00", "2026-04-05T02:30:00+13:00"},
		{"day shift on the spring forward day", "Pacific/Auckland", "06:00", "14:00", false, "2026-09-27", "2026-09-27T06:00:00+13:00", "2026-09-27T14:00:00+13:00"},
	})
	if _, err := everyDay(t, "Pacific/Auckland", "02:30", "08:30", false).Occurrence(day(t, "2026-09-27")); !errors.Is(err, calendar.ErrInvalidWindow) {
		t.Errorf("Auckland 02:30 on the spring forward day: %v", err)
	}
}

// A whole local day that never existed (Samoa skipped 2011-12-30 when it crossed the date line): the offset
// changes by exactly 24 hours, so the day of the month decides whether a wall-clock time exists.
func TestOccurrenceOnADayThatNeverExisted(t *testing.T) {
	skipped := everyDay(t, "Pacific/Apia", "09:00", "17:00", false)
	if _, err := skipped.Occurrence(day(t, "2011-12-30")); !errors.Is(err, calendar.ErrInvalidWindow) {
		t.Errorf("a day shift on the skipped day: %v", err)
	}
	night := everyDay(t, "Pacific/Apia", "22:00", "06:00", true)
	for _, d := range []string{"2011-12-29", "2011-12-30"} {
		if _, err := night.Occurrence(day(t, d)); !errors.Is(err, calendar.ErrInvalidWindow) {
			t.Errorf("a night shift starting %s touches the skipped day: %v", d, err)
		}
	}
	checkOccurrences(t, []occurrenceCase{
		{"the day before", "Pacific/Apia", "09:00", "17:00", false, "2011-12-29", "2011-12-29T09:00:00-10:00", "2011-12-29T17:00:00-10:00"},
		{"the day after", "Pacific/Apia", "09:00", "17:00", false, "2011-12-31", "2011-12-31T09:00:00+14:00", "2011-12-31T17:00:00+14:00"},
		{"a night shift after the skipped day", "Pacific/Apia", "22:00", "06:00", true, "2011-12-31", "2011-12-31T22:00:00+14:00", "2012-01-01T06:00:00+14:00"},
	})
}

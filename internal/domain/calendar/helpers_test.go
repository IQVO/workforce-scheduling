package calendar_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func tod(t testing.TB, s string) shared.TimeOfDay {
	t.Helper()
	v, err := shared.ParseTimeOfDay(s)
	if err != nil {
		t.Fatalf("ParseTimeOfDay(%q): %v", s, err)
	}
	return v
}

func day(t testing.TB, s string) shared.LocalDate {
	t.Helper()
	v, err := shared.ParseLocalDate(s)
	if err != nil {
		t.Fatalf("ParseLocalDate(%q): %v", s, err)
	}
	return v
}

func mustSite(t testing.TB) shared.SiteCode {
	t.Helper()
	s, err := shared.NewSiteCode("WH1")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustCode(t testing.TB, c string) shared.ShiftCode {
	t.Helper()
	v, err := shared.NewShiftCode(c)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

const (
	shiftId1 = "0194f3c2-7b1a-7c3e-8a5d-1234567890ab"
	shiftId2 = "0194f3c2-7b1a-7c3e-9a5d-1234567890ac"
)

func sid(t testing.TB, raw string) shared.ScheduledShiftId {
	t.Helper()
	v, err := shared.NewScheduledShiftId(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func weekdays() []time.Weekday {
	return []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}
}

// dayDef is a valid day-shift definition: 06:00-14:00 in Lisbon, Monday..Friday, one break.
func dayDef(t testing.TB) calendar.PatternDefinition {
	t.Helper()
	return calendar.PatternDefinition{
		Name: "Day", Zone: "Europe/Lisbon", Weekdays: weekdays(),
		Start: tod(t, "06:00"), End: tod(t, "14:00"),
		Breaks: []calendar.PlannedBreak{{OffsetMinutes: 240, Minutes: 30, Paid: false}},
	}
}

// nightDef is a valid overnight definition: 22:00-06:00 in Lisbon, every day.
func nightDef(t testing.TB) calendar.PatternDefinition {
	t.Helper()
	return calendar.PatternDefinition{
		Name: "Night", Zone: "Europe/Lisbon",
		Weekdays: []time.Weekday{time.Sunday, time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday},
		Start:    tod(t, "22:00"), End: tod(t, "06:00"), CrossesMidnight: true,
	}
}

func newPattern(t testing.TB, code string, def calendar.PatternDefinition) *calendar.ShiftPattern {
	t.Helper()
	p, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, code), def)
	if err != nil {
		t.Fatalf("NewShiftPattern: %v", err)
	}
	return p
}

package calendar_test

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// tb is the part of testing.TB that both *testing.T and *rapid.T provide.
type tb interface {
	Helper()
	Fatal(args ...any)
	Fatalf(format string, args ...any)
}

func tod(t tb, s string) shared.TimeOfDay {
	t.Helper()
	v, err := shared.ParseTimeOfDay(s)
	if err != nil {
		t.Fatalf("ParseTimeOfDay(%q): %v", s, err)
	}
	return v
}

func day(t tb, s string) shared.LocalDate {
	t.Helper()
	v, err := shared.ParseLocalDate(s)
	if err != nil {
		t.Fatalf("ParseLocalDate(%q): %v", s, err)
	}
	return v
}

func mustSite(t tb) shared.SiteCode {
	t.Helper()
	s, err := shared.NewSiteCode("WH1")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustCode(t tb, c string) shared.ShiftCode {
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

func sid(t tb, raw string) shared.ScheduledShiftId {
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
func dayDef(t tb) calendar.PatternDefinition {
	t.Helper()
	return calendar.PatternDefinition{
		Name: "Day", Zone: "Europe/Lisbon", Weekdays: weekdays(),
		Start: tod(t, "06:00"), End: tod(t, "14:00"),
		Breaks: []calendar.PlannedBreak{{OffsetMinutes: 240, Minutes: 30, Paid: false}},
	}
}

// nightDef is a valid overnight definition: 22:00-06:00 in Lisbon, every day.
func nightDef(t tb) calendar.PatternDefinition {
	t.Helper()
	return calendar.PatternDefinition{
		Name: "Night", Zone: "Europe/Lisbon",
		Weekdays: []time.Weekday{time.Sunday, time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday},
		Start:    tod(t, "22:00"), End: tod(t, "06:00"), CrossesMidnight: true,
	}
}

func newPattern(t tb, code string, def calendar.PatternDefinition) *calendar.ShiftPattern {
	t.Helper()
	p, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, code), def)
	if err != nil {
		t.Fatalf("NewShiftPattern: %v", err)
	}
	return p
}

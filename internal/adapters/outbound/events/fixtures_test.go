package events_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// shiftID is the id of the shift every fixture builds.
const shiftID = "0194f3c2-7b1a-7c3e-8a5d-1234567890ab"

// raisedAt is the instant the fixtures act at.
var raisedAt = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// nightShift schedules a night shift of a Sao Paulo pattern (offset -03:00) with one paid break, so
// the payload shows an offset that is not UTC and a break list that is not empty.
func nightShift(t *testing.T) *calendar.ScheduledShift {
	t.Helper()
	site, err := shared.NewSiteCode("WH1")
	check(t, err)
	code, err := shared.NewShiftCode("NIGHT")
	check(t, err)
	start, err := shared.ParseTimeOfDay("22:00")
	check(t, err)
	end, err := shared.ParseTimeOfDay("06:00")
	check(t, err)
	p, err := calendar.NewShiftPattern(site, code, calendar.PatternDefinition{
		Name: "Night", Zone: "America/Sao_Paulo",
		Weekdays: []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday},
		Start:    start, End: end, CrossesMidnight: true,
		Breaks: []calendar.PlannedBreak{{OffsetMinutes: 240, Minutes: 30, Paid: true}},
	})
	check(t, err)
	id, err := shared.NewScheduledShiftId(shiftID)
	check(t, err)
	date, err := shared.ParseLocalDate("2026-12-21")
	check(t, err)
	s, err := calendar.ScheduleFromPattern(raisedAt, id, p, date)
	check(t, err)
	return s
}

// reasonCode is the reason the fixtures cancel with.
func reasonCode(t *testing.T) shared.ReasonCode {
	t.Helper()
	r, err := shared.NewReasonCode("SITE_CLOSED")
	check(t, err)
	return r
}

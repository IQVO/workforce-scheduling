package events_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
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

// associateID is the associate every profile fixture is about.
const associateID = "EMP-1042"

// qualificationEvents drives a real work profile through the commands that raise events and returns
// what it raised, in order: a grant with a window (version 2), a grant that does not expire (3), the
// renewal of the first (4) and a revoke (5). Each command happens an hour after the last.
func qualificationEvents(t *testing.T) []profile.Event {
	t.Helper()
	id, err := shared.NewAssociateId(associateID)
	check(t, err)
	site, err := shared.NewSiteCode("WH1")
	check(t, err)
	p, err := profile.Register(raisedAt, id, profile.Contract{HomeSite: site, Employment: profile.Employee, WeeklyMinutes: 2400})
	check(t, err)
	today := day(t, "2026-12-01")
	forklift := profile.Qualification{Name: "forklift", ValidFrom: day(t, "2026-12-01"), ValidUntil: day(t, "2027-11-30")}
	check(t, p.GrantQualification(raisedAt.Add(time.Hour), today, forklift))
	check(t, p.GrantQualification(raisedAt.Add(2*time.Hour), today, profile.Qualification{Name: "Pick-Ünï", ValidFrom: day(t, "2026-12-01")}))
	forklift.ValidUntil = day(t, "2028-11-30")
	check(t, p.GrantQualification(raisedAt.Add(3*time.Hour), today, forklift))
	check(t, p.RevokeQualification(raisedAt.Add(4*time.Hour), "Pick-Ünï"))
	return p.PullEvents()
}

func day(t *testing.T, s string) shared.LocalDate {
	t.Helper()
	d, err := shared.ParseLocalDate(s)
	check(t, err)
	return d
}

// ruleSite is the site every work rule fixture is about.
const ruleSite = "WH1"

// ruleEvents drives a real work rule policy through its two kinds of command and returns what it raised,
// in order: the first definition (version 1) and a change an hour later (version 2) that narrows the
// longest shift.
func ruleEvents(t *testing.T) []rules.Event {
	t.Helper()
	site, err := shared.NewSiteCode(ruleSite)
	check(t, err)
	p, err := rules.Define(site, rules.Rules{MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2880, MaxConsecutiveDays: 6, PublishNoticeDays: 14}, raisedAt)
	check(t, err)
	check(t, p.Change(rules.Rules{MaxShiftMinutes: 480, MinRestMinutes: 720, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 5, PublishNoticeDays: 7}, raisedAt.Add(time.Hour)))
	// the third change names a regular shift: the one event whose data carries the optional key
	check(t, p.Change(rules.Rules{MaxShiftMinutes: 480, MinRestMinutes: 720, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 5, PublishNoticeDays: 7, RegularShiftMinutes: 420}, raisedAt.Add(2*time.Hour)))
	return p.PullEvents()
}

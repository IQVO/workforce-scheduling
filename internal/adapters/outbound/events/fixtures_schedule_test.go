package events_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// scheduleSubject is the CloudEvents subject and the Kafka key of every event of the schedule below.
const scheduleSubject = "WH1/2026-12-21/2027-01-17"

// scheduleEvents drives a real schedule through the commands that raise events and returns what it raised, in
// order: the publication of two assignments (one for an intended path), an amendment that is late, and a
// removal that is not. The shifts are in UTC-03:00, so the instants of the events show the conversion to UTC.
func scheduleEvents(t *testing.T) []schedule.Event {
	t.Helper()
	zone := time.FixedZone("", -3*3600)
	site, err := shared.NewSiteCode("WH1")
	check(t, err)
	key := schedule.ScheduleKey{Site: site, From: day(t, "2026-12-21"), To: day(t, "2027-01-17")}
	shifts := map[shared.ScheduledShiftId]schedule.ShiftFact{}
	add := func(id string, date string, h int) shared.ScheduledShiftId {
		sid, err := shared.NewScheduledShiftId(id)
		check(t, err)
		d := day(t, date)
		start := time.Date(d.Year, d.Month, d.Day, h, 0, 0, 0, zone)
		shifts[sid] = schedule.ShiftFact{Id: sid, Site: site, Date: d, Window: schedule.Window{Start: start, End: start.Add(8 * time.Hour)}}
		return sid
	}
	night := add("0194f3c2-7b1a-7c3e-8a5d-1234567890ab", "2027-01-12", 22)
	day2 := add("0194f3c2-7b1a-7c3e-8a5d-1234567890ac", "2027-01-13", 8)
	soon := add("0194f3c2-7b1a-7c3e-8a5d-1234567890ad", "2026-12-23", 8)
	pick := shared.QualificationName("PICK")
	facts := schedule.Facts{Shifts: shifts, Associates: map[shared.AssociateId]schedule.AssociateFact{
		"EMP-1042": {HomeSite: site, Qualifications: []profile.Qualification{{Name: pick, ValidFrom: day(t, "2026-01-01")}}},
		"EMP-2001": {HomeSite: site},
	}}
	standard := rules.Rules{MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 6, PublishNoticeDays: 7}
	facts.Rules = &standard
	s, err := schedule.Open(key, raisedAt)
	check(t, err)
	check(t, s.Assign(schedule.Assignment{Associate: "EMP-1042", Shift: night, IntendedPath: pick}, facts, raisedAt))
	check(t, s.Assign(schedule.Assignment{Associate: "EMP-2001", Shift: day2}, facts, raisedAt))
	check(t, s.Publish(facts, raisedAt.Add(time.Hour)))
	amended := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC) // three days before `soon`, inside the 7 days of notice
	check(t, s.Assign(schedule.Assignment{Associate: "EMP-2001", Shift: soon}, facts, amended))
	check(t, s.Unassign("EMP-2001", day2, facts, amended.Add(time.Hour)))
	return s.PullEvents()
}

// initiatedPublication is the roster of a site published by an agent through MCP: the SchedulePublished event stamped with
// who published it, as the golden of an agent's publication shows.
func initiatedPublication(t *testing.T) schedule.SchedulePublished {
	t.Helper()
	site, err := shared.NewSiteCode("WH1")
	check(t, err)
	key := schedule.ScheduleKey{Site: site, From: day(t, "2026-12-21"), To: day(t, "2027-01-17")}
	s, err := schedule.Open(key, raisedAt)
	check(t, err)
	standard := rules.Rules{MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 6, PublishNoticeDays: 7}
	by, err := shared.NewInitiator(shared.ViaMCP, "planner-7")
	check(t, err)
	check(t, s.PublishBy(schedule.Facts{Rules: &standard}, raisedAt.Add(time.Hour), by))
	return s.PullEvents()[0].(schedule.SchedulePublished)
}

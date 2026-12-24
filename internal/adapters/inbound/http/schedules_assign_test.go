package http_test

import (
	"reflect"
	"testing"
)

func TestAssignAnAssociateAnswers201WithTheAssignmentAndTheVersion(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	f.grant("EMP-1042", "PICK", "2026-01-01", "")
	mon := f.scheduleOne("2026-12-28")
	a := f.assign("EMP-1042", mon, "PICK")
	if a.status != 201 || a.header.Get("Location") != scheduleBase {
		t.Fatalf("assign = %d %v %s", a.status, a.header, a.body)
	}
	want := map[string]any{
		"associate_id": "EMP-1042", "scheduled_shift_id": mon, "intended_path": "PICK", "shift_date": "2026-12-28",
		"shift_start": "2026-12-28T06:00:00Z", "shift_end": "2026-12-28T14:00:00Z", "schedule_version": 2.0,
	}
	if got := a.json(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("body = %v\nwant   %v", got, want)
	}
	for _, name := range f.store.EventNames() {
		if name == "AssociateScheduled" {
			t.Fatal("an assignment to a draft raised an event")
		}
	}
}

func TestAssignRefusals(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	mon, tue := f.scheduleOne("2026-12-28"), f.scheduleOne("2026-12-29")
	clash := f.oneOff("CLASH", "2026-12-28", "2026-12-28T10:00:00Z", "2026-12-28T18:00:00Z")
	short := f.oneOff("SHORT", "2026-12-29", "2026-12-29T00:00:00Z", "2026-12-29T05:00:00Z")
	outside := f.scheduleOne("2027-01-18")
	f.mustAssign("EMP-1042", mon)
	cancelled := f.oneOff("GONE", "2026-12-30", "2026-12-30T08:00:00Z", "2026-12-30T12:00:00Z")
	f.cancelShift(cancelled)
	for _, tc := range []struct {
		name, body string
		status     int
		slug       string
	}{
		{"an assignment already there", assignBody("EMP-1042", mon, ""), 409, "already-assigned"},
		{"overlapping shifts of one associate", assignBody("EMP-1042", clash, ""), 409, "associate-double-booked"},
		{"less rest than the policy", assignBody("EMP-1042", short, ""), 422, "rest-rule-broken"},
		{"a shift outside the period", assignBody("EMP-1042", outside, ""), 422, "shift-outside-period"},
		{"an associate with no profile", assignBody("GHOST", tue, ""), 422, "no-work-profile"},
		{"a path the associate is not qualified for", assignBody("EMP-1042", tue, "PICK"), 422, "qualification-missing"},
		{"a cancelled shift", assignBody("EMP-1042", cancelled, ""), 422, "shift-not-schedulable"},
		{"a shift that does not exist", assignBody("EMP-1042", "0194f3c2-7b1a-7c3e-8a5d-0000000000ff", ""), 404, "not-found"},
		{"a malformed shift id", assignBody("EMP-1042", "tomorrow", ""), 422, "invalid-scheduled-shift-id"},
		{"a malformed associate id", assignBody(" EMP-1042", tue, ""), 422, "invalid-associate-id"},
		{"a malformed path", assignBody("EMP-1042", tue, " PICK"), 422, "invalid-qualification-name"},
		{"a member the API does not know", `{"associate_id":"EMP-1042","scheduled_shift_id":"` + tue + `","late":true}`, 400, "malformed-request-body"},
	} {
		if a := f.post(scheduleBase+"/assignments", tc.body); a.status != tc.status || a.slug(t) != tc.slug {
			t.Errorf("%s: %d %s, want %d %s", tc.name, a.status, a.body, tc.status, tc.slug)
		}
	}
	if a := f.post("/sites/WH1/work-schedules/2027-03-01/2027-03-07/assignments", assignBody("EMP-1042", tue, "")); a.status != 404 || a.slug(t) != "work-schedule-not-found" {
		t.Errorf("a schedule that is not there: %d %s", a.status, a.body)
	}
}

func TestUnassignAnAssociateAnswers200WithTheScheduleAndRefusesWhatIsNotThere(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	mon := f.scheduleOne("2026-12-28")
	f.mustAssign("EMP-1042", mon)
	if a := f.unassign("EMP-2001", mon); a.status != 409 || a.slug(t) != "not-assigned" {
		t.Fatalf("unassign of nobody = %d %s", a.status, a.body)
	}
	a := f.unassign("EMP-1042", mon)
	if a.status != 200 {
		t.Fatalf("unassign = %d %s", a.status, a.body)
	}
	if m := a.json(t); m["assignment_count"] != 0.0 || m["version"] != 3.0 || m["status"] != "DRAFT" {
		t.Fatalf("schedule = %v", m)
	}
	if a := f.post("/sites/WH1/work-schedules/2027-03-01/2027-03-07/unassignments", `{"associate_id":"EMP-1042","scheduled_shift_id":"`+mon+`"}`); a.status != 404 {
		t.Fatalf("a schedule that is not there = %d %s", a.status, a.body)
	}
	if a := f.post(scheduleBase+"/unassignments", `{"associate_id":"EMP-1042","scheduled_shift_id":"nope"}`); a.status != 422 || a.slug(t) != "invalid-scheduled-shift-id" {
		t.Fatalf("a malformed shift = %d %s", a.status, a.body)
	}
	for _, who := range []string{"", " EMP-1042", "EMP-1042 "} {
		if a := f.post(scheduleBase+"/unassignments", `{"associate_id":"`+who+`","scheduled_shift_id":"`+mon+`"}`); a.status != 422 || a.slug(t) != "invalid-associate-id" {
			t.Fatalf("associate %q = %d %s", who, a.status, a.body)
		}
	}
}

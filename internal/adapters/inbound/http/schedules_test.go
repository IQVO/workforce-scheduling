package http_test

import (
	"reflect"
	"slices"
	"testing"
)

func TestOpenAScheduleAnswers201WithTheDraftAndALocation(t *testing.T) {
	f := rosterFixture(t)
	a := f.openSchedule(openPeriod)
	if a.status != 201 || a.header.Get("Location") != scheduleBase {
		t.Fatalf("open = %d %v %s", a.status, a.header, a.body)
	}
	want := map[string]any{
		"site": "WH1", "from": "2026-12-21", "to": "2027-01-17", "status": "DRAFT", "version": 1.0, "assignment_count": 0.0, "late_changes": 0.0,
		"cancelled_assignments": 0.0, "opened_at": "2026-12-20T12:00:00Z", "updated_at": "2026-12-20T12:00:00Z",
	}
	if got := a.json(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("body = %v\nwant   %v", got, want)
	}
	for _, name := range f.store.EventNames() {
		if name == "SchedulePublished" || name == "AssociateScheduled" {
			t.Fatalf("a draft raised %s", name)
		}
	}
}

func TestOpenAScheduleRefusals(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	for _, tc := range []struct {
		name, site, body string
		status           int
		slug             string
	}{
		{"the same period", "WH1", openPeriod, 409, "schedule-exists"},
		{"an overlapping period", "WH1", `{"from":"2027-01-17","to":"2027-01-20"}`, 409, "schedule-period-overlaps"},
		{"43 days", "WH2", `{"from":"2026-12-21","to":"2027-02-01"}`, 422, "invalid-period"},
		{"it ends before it starts", "WH2", `{"from":"2026-12-21","to":"2026-12-20"}`, 422, "invalid-period"},
		{"a date that is not one", "WH2", `{"from":"21/12/2026","to":"2026-12-22"}`, 422, "invalid-local-date"},
		{"no dates at all", "WH2", `{}`, 422, "invalid-local-date"},
		{"a member the API does not know", "WH2", `{"from":"2026-12-21","to":"2026-12-22","status":"PUBLISHED"}`, 400, "malformed-request-body"},
		{"a blank site", "%20", openPeriod, 400, "invalid-path-parameter"},
	} {
		a := f.post("/sites/"+tc.site+"/work-schedules", tc.body)
		if a.status != tc.status || a.slug(t) != tc.slug {
			t.Errorf("%s: %d %s, want %d %s", tc.name, a.status, a.body, tc.status, tc.slug)
		}
	}
	if a := f.post("/sites/WH2/work-schedules", `{"from":"2026-12-21","to":"2027-01-17"}`); a.status != 201 {
		t.Fatalf("the same days at another site = %d %s", a.status, a.body)
	}
}

func TestAKeyedOpenReplaysTheFirstAnswer(t *testing.T) {
	f := rosterFixture(t)
	first := f.withKey("POST", "/sites/WH1/work-schedules", openPeriod, "open-1")
	again := f.withKey("POST", "/sites/WH1/work-schedules", openPeriod, "open-1")
	if first.status != 201 || again.status != 201 || again.header.Get("Idempotency-Replayed") != "true" || string(first.body) != string(again.body) {
		t.Fatalf("first = %d %s, replay = %d %v %s", first.status, first.body, again.status, again.header, again.body)
	}
}

func TestGetAScheduleWithItsAssignmentsSortedAndTheCancelledOnesCounted(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	mon, tue := f.scheduleOne("2026-12-28"), f.scheduleOne("2026-12-29")
	f.mustAssign("EMP-2001", mon)
	f.mustAssign("EMP-1042", tue)
	if a := f.assign("EMP-1042", mon, ""); a.status != 201 {
		t.Fatalf("assign = %d %s", a.status, a.body)
	}
	f.cancelShift(mon)
	a := f.get(scheduleBase)
	if a.status != 200 {
		t.Fatalf("get = %d %s", a.status, a.body)
	}
	m := a.json(t)
	if m["status"] != "DRAFT" || m["version"] != 4.0 || m["assignment_count"] != 3.0 || m["cancelled_assignments"] != 2.0 {
		t.Fatalf("schedule = %v", m)
	}
	var got []string
	for _, it := range m["assignments"].([]any) {
		row := it.(map[string]any)
		got = append(got, row["associate_id"].(string)+"@"+row["shift_date"].(string))
		if _, has := row["intended_path"]; has {
			t.Fatalf("an assignment with no path carries one: %v", row)
		}
	}
	if want := []string{"EMP-1042@2026-12-28", "EMP-1042@2026-12-29", "EMP-2001@2026-12-28"}; !slices.Equal(got, want) {
		t.Fatalf("assignments = %v, want %v", got, want)
	}
	first := m["assignments"].([]any)[0].(map[string]any)
	if first["shift_start"] != "2026-12-28T06:00:00Z" || first["shift_end"] != "2026-12-28T14:00:00Z" {
		t.Fatalf("window = %v", first)
	}
}

func TestGetAScheduleRefusals(t *testing.T) {
	f := rosterFixture(t)
	for _, tc := range []struct {
		name, target string
		status       int
		slug         string
	}{
		{"a schedule that is not there", "/sites/WH1/work-schedules/2026-12-21/2027-01-17", 404, "work-schedule-not-found"},
		{"a month that does not exist", "/sites/WH1/work-schedules/2026-13-01/2027-01-17", 400, "invalid-path-parameter"},
		{"a day written another way", "/sites/WH1/work-schedules/2026-12-1/2027-01-17", 400, "invalid-path-parameter"},
		{"a blank site", "/sites/%20/work-schedules/2026-12-21/2027-01-17", 400, "invalid-path-parameter"},
		{"a period of 100 days", "/sites/WH1/work-schedules/2026-12-21/2027-03-31", 422, "invalid-period"},
	} {
		if a := f.get(tc.target); a.status != tc.status || a.slug(t) != tc.slug {
			t.Errorf("%s: %d %s, want %d %s", tc.name, a.status, a.body, tc.status, tc.slug)
		}
	}
}

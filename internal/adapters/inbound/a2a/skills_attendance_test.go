package a2a_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// attendance_status over the adherence report and the time off requests of a site.

func TestAttendanceStatusAnswersTheAdherenceReportAndTheTimeOffRequests(t *testing.T) {
	h := newHarness(t).seed().roster()
	away := h.away()
	w := newWire(t, h.deps())

	got := w.skill(t, "attendance_status", map[string]any{"site": "WH1"})
	s := got.section(t, "attendanceStatus")
	rows := list(t, s, "adherence")
	if len(rows) != 2 || s["adherenceHasMore"] != false {
		t.Fatalf("adherence = %+v", rows)
	}
	for _, r := range rows {
		m := r.(map[string]any)
		if text(m, "status") != "pending" || text(m, "site") != "WH1" || text(m, "scheduledStart") == "" {
			t.Fatalf("adherence row = %+v", m)
		}
	}
	if by := s["adherenceByStatus"].(map[string]any); by["pending"].(float64) != 2 {
		t.Fatalf("by status = %+v", by)
	}
	reqs := list(t, s, "timeOff")
	if len(reqs) != 1 {
		t.Fatalf("time off = %+v", reqs)
	}
	r := reqs[0].(map[string]any)
	if text(r, "id") != away || text(r, "associateId") != "EMP-2001" || text(r, "state") != "REQUESTED" || text(r, "reasonCode") != "ANNUAL_LEAVE" {
		t.Fatalf("time off request = %+v", r)
	}
	want := "WH1: 2 adherence rows (2 pending); 1 time off request"
	if got.text != want {
		t.Fatalf("summary = %q, want %q", got.text, want)
	}
}

func TestAttendanceStatusFiltersByAssociateStatusAndDay(t *testing.T) {
	h := newHarness(t).seed().roster()
	h.away()
	w := newWire(t, h.deps())

	one := w.skill(t, "attendance_status", map[string]any{"site": "WH1", "associateId": "EMP-1042"}).section(t, "attendanceStatus")
	if rows := list(t, one, "adherence"); len(rows) != 1 || text(rows[0].(map[string]any), "associateId") != "EMP-1042" {
		t.Fatalf("EMP-1042 adherence = %+v", rows)
	}
	if len(list(t, one, "timeOff")) != 0 {
		t.Fatalf("EMP-1042 asked for no time off: %+v", one["timeOff"])
	}

	day := w.skill(t, "attendance_status", map[string]any{"site": "WH1", "from": "2026-12-29", "to": "2026-12-29"}).section(t, "attendanceStatus")
	if rows := list(t, day, "adherence"); len(rows) != 1 || text(rows[0].(map[string]any), "shiftDate") != "2026-12-29" {
		t.Fatalf("Tuesday adherence = %+v", rows)
	}

	none := w.skill(t, "attendance_status", map[string]any{"site": "WH1", "adherenceStatus": "no_show", "timeOffState": "APPROVED"}).section(t, "attendanceStatus")
	if len(list(t, none, "adherence")) != 0 || len(list(t, none, "timeOff")) != 0 {
		t.Fatalf("no miss and no approval yet: %+v", none)
	}
}

func TestAttendanceStatusReportsANoShowOfAFloorThatIsCollected(t *testing.T) {
	cfg := adherence.DefaultConfig()
	cfg.FactsCollected = true
	h := newHarnessCfg(t, cfg).seed()
	ctx := context.Background()
	_, err := h.schedules.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: h.ref(), AssociateId: "EMP-1042", ScheduledShiftId: h.shifts["mon"], IntendedPath: "PICK"})
	must(t, err)
	_, err = h.schedules.AssignAssociate(ctx, usecases.AssignCmd{ScheduleRef: h.ref(), AssociateId: "EMP-2001", ScheduledShiftId: h.shifts["tue"], IntendedPath: "PACK"})
	must(t, err)
	_, err = h.schedules.PublishSchedule(ctx, h.ref())
	must(t, err)
	h.clock.Set(time.Date(2026, 12, 28, 11, 0, 0, 0, time.UTC)) // three hours into Monday: nobody came
	_, err = h.schedules.UnassignAssociate(ctx, usecases.UnassignCmd{ScheduleRef: h.ref(), AssociateId: "EMP-2001", ScheduledShiftId: h.shifts["tue"]})
	must(t, err)

	got := newWire(t, h.deps()).skill(t, "attendance_status", map[string]any{"site": "WH1", "adherenceStatus": "no_show"})
	s := got.section(t, "attendanceStatus")
	rows := list(t, s, "adherence")
	if len(rows) != 1 || text(rows[0].(map[string]any), "associateId") != "EMP-1042" || rows[0].(map[string]any)["minutesLate"].(float64) != 0 {
		t.Fatalf("no shows = %+v", rows)
	}
}

func TestAttendanceStatusOfOneTimeOffRequestReadsItsState(t *testing.T) {
	h := newHarness(t).seed().roster()
	away := h.away()
	w := newWire(t, h.deps())

	got := w.skill(t, "attendance_status", map[string]any{"timeOffId": away})
	r := got.section(t, "timeOffRequest")
	if text(r, "id") != away || text(r, "state") != "REQUESTED" || text(r, "from") == "" || text(r, "to") == "" {
		t.Fatalf("request = %+v", r)
	}

	_, err := h.timeOff.ApproveTimeOff(context.Background(), away)
	must(t, err)
	after := w.skill(t, "attendance_status", map[string]any{"timeOffId": away}).section(t, "timeOffRequest")
	if text(after, "state") != "APPROVED" || text(after, "approvedAt") == "" {
		t.Fatalf("approved request = %+v", after)
	}
}

func TestAttendanceStatusRefusalsAreAnsweredWithTheRESTProblems(t *testing.T) {
	h := newHarness(t).seed().roster()
	w := newWire(t, h.deps())
	for name, c := range map[string]struct {
		args   map[string]any
		status int
		slug   string
	}{
		"an unknown request":    {map[string]any{"timeOffId": "0194f3c2-7b1a-7c3e-8a5d-000000000999"}, 404, "time-off-not-found"},
		"a bad request id":      {map[string]any{"timeOffId": "nope"}, 422, "invalid-time-off-id"},
		"a bad associate id":    {map[string]any{"site": "WH1", "associateId": "EMP\x01"}, 422, "invalid-associate-id"},
		"a bad adherence state": {map[string]any{"site": "WH1", "adherenceStatus": "absent"}, 400, "invalid-list-query"},
		"a bad time off state":  {map[string]any{"site": "WH1", "timeOffState": "MAYBE"}, 400, "invalid-list-query"},
		"a bad day":             {map[string]any{"site": "WH1", "from": "2026-13-45"}, 422, "invalid-local-date"},
		"a day range reversed":  {map[string]any{"site": "WH1", "from": "2026-12-30", "to": "2026-12-29"}, 400, "invalid-list-query"},
		"a bad site code":       {map[string]any{"site": "WH\x01"}, 422, "invalid-site-code"},
	} {
		t.Run(name, func(t *testing.T) { w.skill(t, "attendance_status", c.args).wantProblem(t, c.status, c.slug) })
	}
}

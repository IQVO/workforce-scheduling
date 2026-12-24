package http_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPublishAnswers200AndRaisesThePublicationThenEveryAssignment(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	mon, tue := f.scheduleOne("2026-12-28"), f.scheduleOne("2026-12-29")
	f.mustAssign("EMP-1042", mon)
	f.mustAssign("EMP-2001", tue)
	since := len(f.store.EventNames())
	a := f.publish()
	if a.status != 200 {
		t.Fatalf("publish = %d %s", a.status, a.body)
	}
	m := a.json(t)
	if m["status"] != "PUBLISHED" || m["version"] != 4.0 || m["published_at"] != "2026-12-20T12:00:00Z" || m["assignment_count"] != 2.0 {
		t.Fatalf("schedule = %v", m)
	}
	if got, want := f.store.EventNames()[since:], []string{"SchedulePublished", "AssociateScheduled", "AssociateScheduled"}; !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	if b := f.publish(); b.status != 409 || b.slug(t) != "schedule-already-published" {
		t.Fatalf("a second publication = %d %s", b.status, b.body)
	}
}

func TestPublishRefusedWholeNamesEveryViolation(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	mon, tue := f.scheduleOne("2026-12-28"), f.scheduleOne("2026-12-29")
	f.mustAssign("EMP-1042", mon)
	f.mustAssign("EMP-2001", tue)
	f.cancelShift(mon)
	f.cancelShift(tue)
	before := len(f.store.EventNames())
	a := f.publish()
	if a.status != 422 || a.slug(t) != "schedule-not-publishable" {
		t.Fatalf("publish = %d %s", a.status, a.body)
	}
	m := a.json(t)
	vs := m["violations"].([]any)
	if m["violation_count"] != 2.0 || len(vs) != 2 {
		t.Fatalf("problem = %v", m)
	}
	first := vs[0].(map[string]any)
	if d, _ := first["detail"].(string); d == "" {
		t.Fatalf("the first violation has no detail: %v", first)
	}
	if first["code"] != "shift-not-schedulable" || first["associate_id"] != "EMP-1042" || first["scheduled_shift_id"] != mon {
		t.Fatalf("first violation = %v", first)
	}
	if len(f.store.EventNames()) != before {
		t.Fatal("a refused publication raised events")
	}
	if got := f.get(scheduleBase).json(t); got["status"] != "DRAFT" || got["version"] != 3.0 {
		t.Fatalf("the refused publication changed the schedule: %v", got)
	}
	if b := f.post("/sites/WH1/work-schedules/2027-03-01/2027-03-07/publications", ""); b.status != 404 {
		t.Fatalf("a schedule that is not there = %d %s", b.status, b.body)
	}
}

func TestAnAmendmentOfAPublishedScheduleRaisesOneEventAndTheListingCountsIt(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	mon, tue := f.scheduleOne("2026-12-28"), f.scheduleOne("2026-12-29")
	f.mustAssign("EMP-1042", mon)
	if a := f.publish(); a.status != 200 {
		t.Fatalf("publish = %d %s", a.status, a.body)
	}
	f.clock.Advance(72 * time.Hour) // the Monday is now inside the 7 notice days
	since := len(f.store.EventNames())
	f.mustAssign("EMP-2001", tue)
	a := f.unassign("EMP-1042", mon)
	if a.status != 200 || a.json(t)["version"] != 5.0 || a.json(t)["status"] != "PUBLISHED" {
		t.Fatalf("unassign = %d %s", a.status, a.body)
	}
	if got, want := f.store.EventNames()[since:], []string{"AssociateScheduled", "AssociateUnscheduled"}; !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	list := f.get("/work-schedules?status=PUBLISHED")
	items := list.json(t)["items"].([]any)
	if list.status != 200 || len(items) != 1 || items[0].(map[string]any)["late_changes"] != 2.0 {
		t.Fatalf("listing = %d %s", list.status, list.body)
	}
}

// A publication takes no request body: one that is sent is not read, the schedule is published as without it, and the
// answer is the published schedule (the body of the answer is the schedule, whatever the request carried).
func TestAPublicationIgnoresARequestBody(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	f.mustAssign("EMP-1042", f.scheduleOne("2026-12-28"))
	a := f.post(scheduleBase+"/publications", `{"status":"DRAFT","violations":["ignored"]}`)
	if a.status != 200 {
		t.Fatalf("publication with a body = %d %s", a.status, a.body)
	}
	if m := a.json(t); m["status"] != "PUBLISHED" || m["assignment_count"] != 1.0 {
		t.Fatalf("schedule = %v", m)
	}
}

// The REST publication names no agent: the SchedulePublished it raises carries no initiated_by (only a publication through
// the MCP tool does, ADR 0015).
func TestRESTPublishStampsNoInitiatorOnSchedulePublished(t *testing.T) {
	f := rosterFixture(t)
	f.mustOpen()
	f.mustAssign("EMP-1042", f.scheduleOne("2026-12-28"))
	if a := f.publish(); a.status != 200 {
		t.Fatalf("publish = %d %s", a.status, a.body)
	}
	seen := 0
	for _, m := range f.store.Messages() {
		if !strings.HasSuffix(m.EventType, ".SchedulePublished") {
			continue
		}
		seen++
		var env struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(m.Value, &env); err != nil {
			t.Fatal(err)
		}
		if _, has := env.Data["initiated_by"]; has {
			t.Fatalf("a REST publication carries initiated_by: %v", env.Data)
		}
	}
	if seen != 1 {
		t.Fatalf("%d SchedulePublished messages, want 1", seen)
	}
}

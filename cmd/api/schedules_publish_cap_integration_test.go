//go:build integration

package main

import (
	"fmt"
	"testing"
)

// A publication refused for 150 violations answers 422 with the first 100 (each with its detail) and the count of all 150,
// writes no event row and leaves the schedule at its version.
func TestARefusedPublicationListsAHundredViolationsAndCountsThemAll(t *testing.T) {
	r := newRoster(t, map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	r.open(t)
	for i := range 150 {
		id := fmt.Sprintf("BULK-%03d", i)
		r.call2(t, "POST", "/work-profiles", "bp-"+id, fmt.Sprintf(`{"associate_id":%q,"home_site":"WH1","employment":"EMPLOYEE","contracted_weekly_minutes":2400}`, id), 201)
		r.assign(t, "ba-"+id, id, r.a, 201)
	}
	r.call2(t, "POST", "/scheduled-shifts/"+r.a+"/cancellations", "cc", `{"reason":"WEATHER"}`, 200)
	pool := r.outboxPool()
	before := count(t, pool, `SELECT count(*) FROM outbox_events`)
	code, _, body := r.call("POST", r.schedulePath+"/publications", "pub-cap", "")
	m := asMap(t, body)
	listed, _ := m["violations"].([]any)
	if code != 422 || len(listed) != 100 || m["violation_count"] != 150.0 {
		t.Fatalf("answer %d with %d violations listed and a count of %v; want 422, 100 and 150", code, len(listed), m["violation_count"])
	}
	for i, v := range listed {
		if d, _ := v.(map[string]any)["detail"].(string); d == "" {
			t.Fatalf("violation %d has no detail: %v", i, v)
		}
	}
	if after := count(t, pool, `SELECT count(*) FROM outbox_events`); after != before {
		t.Fatalf("a refused publication wrote %d outbox rows", after-before)
	}
	if n := count(t, pool, `SELECT count(*) FROM work_schedules WHERE status = 'DRAFT' AND version = 151`); n != 1 {
		t.Fatal("the schedule moved on a refused publication")
	}
}

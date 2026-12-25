//go:build integration

package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
)

const (
	timeOffApprovedType = "com.warehouse.wms.workforce-scheduling.timeoff.TimeOffApproved"
	problemBase         = "https://errors.workforce-scheduling.warehouse-systems.dev/"
)

func (r *roster) requestTimeOff(t *testing.T, key, who string) string {
	t.Helper()
	body := r.call2(t, "POST", "/sites/WH1/time-off-requests", key,
		fmt.Sprintf(`{"associate_id":%q,"reason_code":"ANNUAL_LEAVE","from_date":%q,"to_date":%q,"zone":"UTC"}`, who, day(10), day(10)), 201)
	return asMap(t, body)["id"].(string)
}

func (r *roster) decide(t *testing.T, key, id, decision string, want int) map[string]any {
	t.Helper()
	return asMap(t, r.call2(t, "POST", "/time-off-requests/"+id+"/"+decision, key, "", want))
}

// A flow through HTTP over real Postgres and Kafka: an approved request keeps its associate off the roster, a cancelled one
// frees the day, an approval over a published assignment is refused naming it until the planner takes it off, and the topic
// carries only what was approved, among the roster's own events and in the order things happened.
func TestTimeOffKeepsAnAssociateOffTheRosterAndIsAnnouncedOnApproval(t *testing.T) {
	r := newRoster(t, nil)
	pool := r.outboxPool()
	eventually(t, "the setup events to be published", 30*time.Second, func() bool { return unpublished(t, pool) == 0 })
	mark := kafkatest.EndOffset(t, events.TopicEvents)
	r.open(t)

	first := r.requestTimeOff(t, "t-1", "EMP-1")
	if m := r.decide(t, "d-1", first, "approvals", 200); m["state"] != "APPROVED" || m["version"] != 2.0 || m["from"] == m["to"] {
		t.Fatalf("approval = %v", m)
	}
	if got := asMap(t, r.assign(t, "a-1", "EMP-1", r.a, 422))["type"]; got != problemBase+"assignment-inside-time-off" {
		t.Fatalf("an assignment inside approved time off = %v", got)
	}
	r.assign(t, "a-2", "EMP-2", r.a, 201) // another associate is not blocked
	r.decide(t, "d-2", first, "cancellations", 200)
	r.assign(t, "a-3", "EMP-1", r.a, 201) // the day is free once the request is cancelled
	r.call2(t, "POST", r.schedulePath+"/publications", "pub-1", "", 200)

	second := r.requestTimeOff(t, "t-2", "EMP-1")
	refused := r.decide(t, "d-3", second, "approvals", 409)
	if refused["type"] != problemBase+"time-off-overlaps-schedule" || refused["assignment_count"] != 1.0 || refused["assignments"].([]any)[0].(map[string]any)["scheduled_shift_id"] != r.a {
		t.Fatalf("approval over a published assignment = %v", refused)
	}
	r.call2(t, "POST", r.schedulePath+"/unassignments", "u-1", fmt.Sprintf(`{"associate_id":"EMP-1","scheduled_shift_id":%q}`, r.a), 200)
	r.decide(t, "d-4", second, "approvals", 200)

	got := decodeMessages(t, kafkatest.ReadFrom(t, events.TopicEvents, mark, 6, 90*time.Second))
	eventually(t, "the outbox to drain", 30*time.Second, func() bool { return unpublished(t, pool) == 0 })
	if end := kafkatest.EndOffset(t, events.TopicEvents); end != mark+6 {
		t.Fatalf("the topic grew by %d messages, want exactly 6: a request, a refusal, a cancellation and a decline announce nothing", end-mark)
	}
	// The topic has partitions and the keys differ (the schedule, the associate of an assignment, the associate of a time off),
	// so the order across keys is not the order of the commands: what is held is what was announced, and the order within the
	// key of the time off, which is the order of the approvals.
	byType := map[string][]wireEvent{}
	for _, e := range got {
		byType[e.Type] = append(byType[e.Type], e)
	}
	for typ, n := range map[string]int{timeOffApprovedType: 2, schedulePublishedType: 1, associateScheduledType: 2, associateUnscheduledTyp: 1} {
		if len(byType[typ]) != n {
			t.Errorf("%d messages of %s, want %d: %v", len(byType[typ]), typ, n, got)
		}
	}
	if len(byType[timeOffApprovedType]) == 2 {
		assertTimeOffApproved(t, byType[timeOffApprovedType][0], first, 2)
		assertTimeOffApproved(t, byType[timeOffApprovedType][1], second, 2)
	}
}

func assertTimeOffApproved(t *testing.T, e wireEvent, id string, version float64) {
	t.Helper()
	d := e.Data
	if e.Key != "WH1/EMP-1" || e.Subject != "WH1/EMP-1" || e.SpecVersion != "1.0" || e.Source != "/warehouse/workforce-scheduling" || d["time_off_id"] != id || d["site"] != "WH1" ||
		d["associate_id"] != "EMP-1" || d["reason_code"] != "ANNUAL_LEAVE" || d["version"] != version || d["occurred_at"] != e.Time ||
		d["from"] != day(10)+"T00:00:00Z" || d["to"] != day(11)+"T00:00:00Z" || len(d) != 8 {
		t.Errorf("TimeOffApproved = %+v", e)
	}
}

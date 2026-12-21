//go:build integration

package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const (
	scheduledType = "com.warehouse.wms.workforce-scheduling.shift.ShiftScheduled"
	cancelledType = "com.warehouse.wms.workforce-scheduling.shift.ShiftCancelled"
	traceID       = "0af7651916cd43dd8448eb211c80319c"
	traceparent   = "00-" + traceID + "-b7ad6b7169203331-01"
)

// A flow through HTTP ends on the topic: every event once, the events of one shift in the order they
// happened, with the CloudEvents attributes and the trace context of the request that raised them,
// and nothing more after the outbox drained (a replayed request announces nothing).
func TestTheFlowIsPublishedOnceInOrderPerShiftWithItsEnvelope(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), nil)
	pool := b.outboxPool()
	b.definePattern()
	mark := kafkatest.EndOffset(t, events.TopicEvents)

	ids := b.scheduleRange("range-1", "2027-03-01", "2027-03-03", map[string]string{"traceparent": traceparent})
	if len(ids) != 3 {
		t.Fatalf("scheduled %d shifts, want 3", len(ids))
	}
	if code, _, body := b.call("POST", "/scheduled-shifts/"+ids[0]+"/reschedules", "re-1", `{"start":"2027-03-01T07:00:00Z","end":"2027-03-01T15:00:00Z"}`); code != 200 {
		t.Fatalf("reschedule = %d %s", code, body)
	}
	for i, id := range []string{ids[0], ids[1]} {
		if code, _, body := b.call("POST", "/scheduled-shifts/"+id+"/cancellations", "cancel-"+id[len(id)-4:], `{"reason":"SITE_CLOSED"}`); code != 200 {
			t.Fatalf("cancel %d = %d %s", i, code, body)
		}
	}
	// a replay of the first cancellation answers from the stored answer and raises nothing
	if code, hdr, _ := b.call("POST", "/scheduled-shifts/"+ids[0]+"/cancellations", "cancel-"+ids[0][len(ids[0])-4:], `{"reason":"SITE_CLOSED"}`); code != 200 || hdr.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay = %d %v", code, hdr)
	}
	// a refusal (a reschedule of a cancelled shift) raises nothing either
	if code, _, _ := b.call("POST", "/scheduled-shifts/"+ids[0]+"/reschedules", "re-2", `{"start":"2027-03-01T08:00:00Z","end":"2027-03-01T16:00:00Z"}`); code != 409 {
		t.Fatalf("reschedule of a cancelled shift = %d, want 409", code)
	}
	const want = 3 + 1 + 2 // three schedules, one reschedule, two cancellations
	got := decodeMessages(t, kafkatest.ReadFrom(t, events.TopicEvents, mark, want, 90*time.Second))
	eventually(t, "the outbox to drain", 30*time.Second, func() bool { return unpublished(t, pool) == 0 })
	if n := count(t, pool, `SELECT count(*) FROM outbox_events`); n != want {
		t.Fatalf("the outbox holds %d rows, want %d", n, want)
	}
	if end := kafkatest.EndOffset(t, events.TopicEvents); end != mark+want {
		t.Fatalf("the topic grew by %d messages, want exactly %d (nothing twice)", end-mark, want)
	}
	assertEnvelopes(t, got)
	assertPerShiftOrder(t, got, ids)
	if tp := got[0].Headers["traceparent"]; !strings.HasPrefix(tp, "00-"+traceID+"-") {
		t.Fatalf("traceparent of the first event = %q, want the trace %s of the request", tp, traceID)
	}
}

func assertEnvelopes(t *testing.T, got []wireEvent) {
	t.Helper()
	seen := map[string]bool{}
	for i, e := range got {
		if e.SpecVersion != "1.0" || e.Source != "/warehouse/workforce-scheduling" || e.DataContentType != "application/json" || e.ID == "" || e.Time == "" {
			t.Errorf("message %d attributes = %+v", i, e)
		}
		name := e.Type[strings.LastIndex(e.Type, ".")+1:]
		if e.Type != scheduledType && e.Type != cancelledType || e.DataSchema != "urn:warehouse:workforce-scheduling:events:"+name+":v1" {
			t.Errorf("message %d type %q dataschema %q", i, e.Type, e.DataSchema)
		}
		if e.Key != e.Subject || e.Subject != e.Data["scheduled_shift_id"] {
			t.Errorf("message %d key %q subject %q data id %v: all three are the shift id", i, e.Key, e.Subject, e.Data["scheduled_shift_id"])
		}
		if e.Headers["content-type"] != "application/cloudevents+json; charset=UTF-8" {
			t.Errorf("message %d content-type = %q", i, e.Headers["content-type"])
		}
		if seen[e.ID] {
			t.Errorf("event id %s was published twice", e.ID)
		}
		seen[e.ID] = true
	}
}

// assertPerShiftOrder checks what each shift announced, in order: its schedule, then (for the first
// shift) the reschedule and the cancellation, versions strictly increasing.
func assertPerShiftOrder(t *testing.T, got []wireEvent, ids []string) {
	t.Helper()
	byShift := map[string][]string{}
	last := map[string]float64{}
	for _, e := range got {
		v := e.Data["version"].(float64)
		if v <= last[e.Subject] {
			t.Errorf("shift %s: version %v after %v", e.Subject, v, last[e.Subject])
		}
		last[e.Subject] = v
		byShift[e.Subject] = append(byShift[e.Subject], e.Type[strings.LastIndex(e.Type, ".")+1:])
	}
	want := map[string][]string{
		ids[0]: {"ShiftScheduled", "ShiftScheduled", "ShiftCancelled"},
		ids[1]: {"ShiftScheduled", "ShiftCancelled"},
		ids[2]: {"ShiftScheduled"},
	}
	if !reflect.DeepEqual(byShift, want) {
		t.Fatalf("announced per shift = %v, want %v", byShift, want)
	}
}

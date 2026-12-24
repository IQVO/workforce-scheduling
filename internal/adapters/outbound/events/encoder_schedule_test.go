package events_test

import (
	"context"
	"testing"
)

// The schedule events, encoded from a real schedule, are the golden envelopes: the topic, the key and
// subject (site/from/to), the type with the schedule entity, the attributes and the data of each, with the
// content type header.
func TestScheduleEnvelopeGoldenFiles(t *testing.T) {
	evs := scheduleEvents(t)
	if len(evs) != 5 {
		t.Fatalf("the fixture raised %d events: %v", len(evs), evs)
	}
	for i, tc := range []struct{ name, typ string }{
		{"schedule_published", "SchedulePublished"}, {"associate_scheduled", "AssociateScheduled"}, {"", "AssociateScheduled"},
		{"associate_scheduled_late", "AssociateScheduled"}, {"associate_unscheduled", "AssociateUnscheduled"},
	} {
		if tc.name == "" {
			continue // the second assignment of the publication has no golden of its own
		}
		t.Run(tc.name, func(t *testing.T) {
			m, err := encoderWithID(goldenIDs[tc.name]).Encode(context.Background(), evs[i])
			check(t, err)
			golden(t, tc.name, m.Value)
			if m.Topic != "warehouse.workforce-scheduling.events" || string(m.Key) != scheduleSubject || m.EventID != goldenIDs[tc.name] {
				t.Fatalf("topic %q key %q id %q", m.Topic, m.Key, m.EventID)
			}
			if want := "com.warehouse.wms.workforce-scheduling.schedule." + tc.typ; m.EventType != want {
				t.Fatalf("type = %q, want %q", m.EventType, want)
			}
			if got := m.Headers; len(got) != 1 || got[0].Key != "content-type" || got[0].Value != "application/cloudevents+json; charset=UTF-8" {
				t.Fatalf("headers = %+v, want only the content type", got)
			}
		})
	}
}

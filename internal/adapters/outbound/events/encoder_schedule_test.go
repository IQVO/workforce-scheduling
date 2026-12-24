package events_test

import (
	"context"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The schedule events, encoded from a real schedule, are the golden envelopes: the topic, the key and
// subject (site/from/to for the publication, site/from/to/associate for an assignment, so the assignments of a
// roster spread over the partitions and the relay sends them in one batch), the type with the schedule entity, the
// attributes and the data of each, with the content type header.
func TestScheduleEnvelopeGoldenFiles(t *testing.T) {
	evs := scheduleEvents(t)
	if len(evs) != 5 {
		t.Fatalf("the fixture raised %d events: %v", len(evs), evs)
	}
	for i, tc := range []struct{ name, typ, key string }{
		{"schedule_published", "SchedulePublished", scheduleSubject}, {"associate_scheduled", "AssociateScheduled", scheduleSubject + "/EMP-1042"}, {"", "AssociateScheduled", ""},
		{"associate_scheduled_late", "AssociateScheduled", scheduleSubject + "/EMP-2001"}, {"associate_unscheduled", "AssociateUnscheduled", scheduleSubject + "/EMP-2001"},
	} {
		if tc.name == "" {
			continue // the second assignment of the publication has no golden of its own
		}
		t.Run(tc.name, func(t *testing.T) {
			m, err := encoderWithID(goldenIDs[tc.name]).Encode(context.Background(), evs[i])
			check(t, err)
			golden(t, tc.name, m.Value)
			if m.Topic != "warehouse.workforce-scheduling.events" || string(m.Key) != tc.key || m.EventID != goldenIDs[tc.name] {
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

// An assignment event of an associate that is not a valid id has no key: the envelope refuses it, instead of publishing
// it under the key of the schedule (where it would queue behind every other assignment of the roster).
func TestAnAssignmentEventOfAnInvalidAssociateIsRefused(t *testing.T) {
	evs := scheduleEvents(t)
	scheduled := evs[1].(schedule.AssociateScheduled)
	unscheduled := evs[4].(schedule.AssociateUnscheduled)
	for _, who := range []shared.AssociateId{"", "bad\x00id", "bad\xffid"} {
		scheduled.AssociateId, unscheduled.AssociateId = who, who
		for _, ev := range []schedule.Event{scheduled, unscheduled} {
			if _, err := encoderWithID(goldenIDs["associate_scheduled"]).Encode(context.Background(), ev); err == nil {
				t.Errorf("%T of the associate %q was encoded", ev, who)
			}
		}
	}
}

// A publication an agent made carries who made it, and one nobody stamped does not carry the key at all.
func TestSchedulePublishedByAnAgentCarriesTheInitiator(t *testing.T) {
	ev := initiatedPublication(t)
	m, err := encoderWithID(goldenIDs["schedule_published_by_agent"]).Encode(context.Background(), ev)
	check(t, err)
	golden(t, "schedule_published_by_agent", m.Value)

	plain := ev
	plain.InitiatedBy = shared.Initiator{}
	m, err = encoderWithID(goldenIDs["schedule_published"]).Encode(context.Background(), plain)
	check(t, err)
	if strings.Contains(string(m.Value), "initiated_by") {
		t.Fatalf("a publication nobody stamped carries initiated_by: %s", m.Value)
	}
}

//go:build integration

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
)

const (
	attendanceTopic   = "warehouse.workforce.events"
	attendanceDLQ     = attendanceTopic + ".dlq"
	missedType        = "com.warehouse.wms.workforce-scheduling.adherence.ScheduleAdherenceMissed"
	producerSpecOfWFM = "../../internal/adapters/inbound/kafka/testdata/workforce-management.asyncapi.yaml"
)

// workforceExample returns a copy of an example of workforce-management's own pinned contract: the facts of this flow are the
// producer's real examples with the id, the associate, the site and the time of this run written over them.
func workforceExample(t *testing.T, message, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(producerSpecOfWFM)
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Components struct {
			Messages map[string]struct {
				Examples []struct {
					Name    string         `yaml:"name"`
					Payload map[string]any `yaml:"payload"`
				} `yaml:"examples"`
			} `yaml:"messages"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	for _, ex := range spec.Components.Messages[message].Examples {
		if ex.Name == name {
			b, err := json.Marshal(ex.Payload)
			if err != nil {
				t.Fatal(err)
			}
			var out map[string]any
			if err := json.Unmarshal(b, &out); err != nil {
				t.Fatal(err)
			}
			return out
		}
	}
	t.Fatalf("the pinned contract has no example %s/%s", message, name)
	return nil
}

// attendanceFact is the producer's example of a start or an end with this run's id, associate, site and time; a site of ""
// is the producer's legacy fact, which omits site_code.
func attendanceFact(t *testing.T, started bool, id, associate, site string, at time.Time) kafkatest.Message {
	t.Helper()
	message, example := "AssociateShiftEndedIntegration", "clockedOutAtSite"
	if started {
		message, example = "AssociateShiftStartedIntegration", "clockedInAtSite"
	}
	e := workforceExample(t, message, example)
	d := e["data"].(map[string]any)
	d["associate_id"] = associate
	if site == "" {
		delete(d, "site_code")
	} else {
		d["site_code"] = site
	}
	e["id"], e["subject"], e["time"] = id, associate, at.UTC().Format(time.RFC3339)
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return kafkatest.Message{Key: associate, Value: raw}
}

// attendanceCounter reads how many messages of an outcome the attendance consumer of the booted api has counted.
func (b *booted) attendanceCounter(outcome string) int {
	b.t.Helper()
	_, _, body := b.call("GET", "/metrics", "", "")
	prefix := `workforce_scheduling_attendance_messages_total{outcome="` + outcome + `"} `
	for _, line := range strings.Split(string(body), "\n") {
		if rest, ok := strings.CutPrefix(line, prefix); ok {
			var n int
			if _, err := fmt.Sscan(rest, &n); err != nil {
				b.t.Fatalf("metric line %q: %v", line, err)
			}
			return n
		}
	}
	b.t.Fatalf("the outcome %q is not exposed", outcome)
	return 0
}

func (b *booted) waitAttendance(outcome string, base, n int) {
	b.t.Helper()
	eventually(b.t, fmt.Sprintf("%d %s attendance message(s) to be counted", n, outcome), 90*time.Second, func() bool { return b.attendanceCounter(outcome) >= base+n })
}

// waitAdherence waits for the row to say the status at the version, over REST, and returns it.
func (b *booted) waitAdherence(shift, associate, status string, version float64) map[string]any {
	b.t.Helper()
	var row map[string]any
	eventually(b.t, fmt.Sprintf("adherence %s/%s to say %s at version %v", shift, associate, status, version), 60*time.Second, func() bool {
		code, _, body := b.call("GET", "/adherence/"+shift+"/"+associate, "", "")
		if code != 200 {
			return false
		}
		row = asMap(b.t, body)
		return row["status"] == status && row["version"] == version
	})
	return row
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// A flow through the booted api over real Postgres and Kafka, on a clock the test moves: a roster is published, the producer's
// real examples go onto its topic, and the rows, the REST reads and the events of the misses follow in order with their
// versions. A late start is announced once, the end that follows changes the row and announces nothing, a redelivery changes
// nothing, a fact without a site is only listed, a message that breaks the contract is dead-lettered, and a no show is judged
// by the sweeper when the clock passes its limit.
func TestTheAdherenceFollowsTheFloorThroughKafkaAndPostgres(t *testing.T) {
	kafkatest.EnsureTopic(t, attendanceTopic)
	kafkatest.EnsureTopic(t, attendanceDLQ)
	kafkatest.BootstrapGroupCoordinator(t)
	run := fmt.Sprintf("r%d", time.Now().UnixNano())
	group := "attendance-flow-" + run
	clock := memory.NewFixedClock(time.Now().UTC())
	r := newRosterWithClock(t, map[string]string{"ATTENDANCE_CONSUMER_GROUP": group, "ATTENDANCE_SWEEP_INTERVAL": "50ms"}, clock)
	pool := r.outboxPool()
	// The group starts at the earliest offset, so it first reads what earlier runs left on the shared topic (their facts are
	// ahead of this clock: poison, never applied): wait until it has committed past all of it, then until the outbox is
	// drained, and only then take the marks.
	end := kafkatest.EndOffset(t, attendanceTopic)
	eventually(t, "the consumer to catch up with the topic", 90*time.Second, func() bool { return end == 0 || kafkatest.CommittedOffset(t, group, attendanceTopic) >= end })
	eventually(t, "the outbox to drain", 60*time.Second, func() bool { return unpublished(t, pool) == 0 })
	mark := kafkatest.EndOffset(t, events.TopicEvents)
	dlqMark := kafkatest.EndOffset(t, attendanceDLQ)
	applied, dup, unmatched, poison := r.attendanceCounter("applied"), r.attendanceCounter("duplicate"), r.attendanceCounter("unmatched"), r.attendanceCounter("poison")

	// EMP-1 is on A (day 10, 08:00-16:00) and EMP-2 on C (day 11, 00:00-05:00); nothing is judged before the publication
	r.open(t)
	r.assign(t, "a-1", "EMP-1", r.a, 201)
	r.assign(t, "a-2", "EMP-2", r.c, 201)
	if code, _, _ := r.call("GET", "/adherence/"+r.a+"/EMP-1", "", ""); code != 404 {
		t.Fatalf("a draft has adherence: %d", code)
	}
	r.call2(t, "POST", r.schedulePath+"/publications", "pub-1", "", 200)
	r.waitAdherence(r.a, "EMP-1", "pending", 1)
	r.waitAdherence(r.c, "EMP-2", "pending", 1)

	// a start 25 minutes after the window opened is late, announced once
	aStart := mustTime(t, day(10)+"T08:00:00Z")
	clock.Set(aStart.Add(25 * time.Minute))
	kafkatest.Produce(t, attendanceTopic, attendanceFact(t, true, run+"-1", "EMP-1", "WH1", aStart.Add(25*time.Minute)))
	r.waitAttendance("applied", applied, 1)
	if row := r.waitAdherence(r.a, "EMP-1", "late", 2); row["minutes_late"] != 25.0 || row["started_at"] != aStart.Add(25*time.Minute).Format(time.RFC3339) || row["site"] != "WH1" {
		t.Fatalf("row = %v", row)
	}
	// the same id again changes nothing
	kafkatest.Produce(t, attendanceTopic, attendanceFact(t, true, run+"-1", "EMP-1", "WH1", aStart.Add(25*time.Minute)))
	r.waitAttendance("duplicate", dup, 1)
	// the end changes the row and announces nothing
	aEnd := mustTime(t, day(10)+"T16:00:00Z")
	clock.Set(aEnd.Add(time.Minute))
	kafkatest.Produce(t, attendanceTopic, attendanceFact(t, false, run+"-2", "EMP-1", "WH1", aEnd))
	if row := r.waitAdherence(r.a, "EMP-1", "late", 3); row["ended_at"] != aEnd.Format(time.RFC3339) {
		t.Fatalf("row = %v", row)
	}
	// a fact that names no site is kept and listed, and moves no row; a message that breaks the contract is dead-lettered
	kafkatest.Produce(t, attendanceTopic, attendanceFact(t, true, run+"-3", "EMP-2", "", aEnd))
	r.waitAttendance("unmatched", unmatched, 1)
	kafkatest.Produce(t, attendanceTopic, kafkatest.Message{Key: "k", Value: []byte(`{"not":"a cloud event"}`)})
	r.waitAttendance("poison", poison, 1)
	code, _, body := r.call("GET", "/adherence/unmatched", "", "")
	if m := asMap(t, body); code != 200 || m["count"] != 1.0 || m["items"].([]any)[0].(map[string]any)["event_id"] != run+"-3" {
		t.Fatalf("unmatched = %d %s", code, body)
	}
	if dead := kafkatest.ReadFrom(t, attendanceDLQ, dlqMark, 1, 60*time.Second); string(dead[0].Value) != `{"not":"a cloud event"}` {
		t.Fatalf("dead letter = %s", dead[0].Value)
	}
	if row := r.waitAdherence(r.c, "EMP-2", "pending", 1); row["started_at"] != nil {
		t.Fatalf("a fact without a site moved a row: %v", row)
	}

	// nobody came for C: the sweeper judges it when the clock passes the no show limit
	cStart := mustTime(t, day(11)+"T00:00:00Z")
	clock.Set(cStart.Add(61 * time.Minute))
	r.waitAdherence(r.c, "EMP-2", "no_show", 2)

	eventually(t, "the outbox to drain", 30*time.Second, func() bool { return unpublished(t, pool) == 0 })
	got := decodeMessages(t, kafkatest.ReadFrom(t, events.TopicEvents, mark, int(kafkatest.EndOffset(t, events.TopicEvents)-mark), 90*time.Second))
	assertMissedEvents(t, got, r, aStart, cStart)
}

// assertMissedEvents checks the two misses among the events of the flow: the late start and then the no show, each keyed and
// subjected by site/shift/associate, at the version of the row, with the minutes and the time of the instant it was judged.
func assertMissedEvents(t *testing.T, got []wireEvent, r *roster, aStart, cStart time.Time) {
	t.Helper()
	var missed []wireEvent
	for _, e := range got {
		if e.Type == missedType {
			missed = append(missed, e)
		}
	}
	if len(missed) != 2 {
		t.Fatalf("%d adherence events, want exactly 2 (an end, a redelivery, a fact without a site and a draft announce nothing): %+v", len(missed), missed)
	}
	for i, want := range []struct {
		shift, who, outcome string
		late                float64
		start               time.Time
		at                  time.Time
	}{
		{r.a, "EMP-1", "late", 25, aStart, aStart.Add(25 * time.Minute)},
		{r.c, "EMP-2", "no_show", 0, cStart, cStart.Add(61 * time.Minute)},
	} {
		e := missed[i]
		key := "WH1/" + want.shift + "/" + want.who
		if e.Key != key || e.Subject != key || e.Data["outcome"] != want.outcome || e.Data["version"] != 2.0 || e.Data["minutes_late"] != want.late ||
			e.Data["scheduled_start"] != want.start.Format(time.RFC3339) || e.Data["occurred_at"] != e.Time || e.Data["site"] != "WH1" ||
			e.DataSchema != "urn:warehouse:workforce-scheduling:events:ScheduleAdherenceMissed:v1" || e.Time != want.at.Format(time.RFC3339) {
			t.Errorf("adherence event %d = %+v, want %s %s", i, e, want.outcome, key)
		}
	}
}

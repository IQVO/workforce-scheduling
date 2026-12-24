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
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
)

const (
	planTopic    = "warehouse.warehouse-planning.events"
	planDLQTopic = planTopic + ".dlq"
	gapType      = "com.warehouse.wms.workforce-scheduling.coverage.CoverageGapDetected"
	pinnedSpec   = "../../internal/adapters/inbound/kafka/testdata/warehouse-planning.asyncapi.yaml"
)

// producerExample returns a copy of an example of the producer's own pinned contract: the events of this flow are the
// producer's real examples with the keys of this run written over them.
func producerExample(t *testing.T, message, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(pinnedSpec)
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

// planMessage is the producer's example with this run's id, site, shift key, path, heads, version and (when not empty) scheduled shift.
func planMessage(t *testing.T, example, id, shiftKey, scheduled, path string, heads, version int) kafkatest.Message {
	t.Helper()
	e := producerExample(t, "LabourPlanCommitted", example)
	d := e["data"].(map[string]any)
	d["site_id"], d["shift_id"], d["path_id"], d["planned_heads"], d["version"] = "WH1", shiftKey, path, heads, version
	if scheduled != "" {
		d["scheduled_shift_id"] = scheduled
	} else {
		delete(d, "scheduled_shift_id")
	}
	subject := fmt.Sprintf("WH1/%s/%s", shiftKey, path)
	e["id"], e["subject"] = id, subject
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return kafkatest.Message{Key: subject, Value: raw}
}

// counter reads how many messages of an outcome the consumer of the booted api has counted.
func (b *booted) counter(outcome string) int {
	b.t.Helper()
	_, _, body := b.call("GET", "/metrics", "", "")
	prefix := `workforce_scheduling_labour_plan_messages_total{outcome="` + outcome + `"} `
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

// waitFor is how many messages of an outcome the consumer must have counted beyond base.
func (b *booted) waitFor(outcome string, base, n int) {
	b.t.Helper()
	eventually(b.t, fmt.Sprintf("%d %s message(s) to be counted", n, outcome), 90*time.Second, func() bool { return b.counter(outcome) >= base+n })
}

// coverageRow reads one coverage row over REST.
func (b *booted) coverageRow(shift, path string) map[string]any {
	b.t.Helper()
	code, _, body := b.call("GET", "/coverage/"+shift+"/"+path, "", "")
	if code != 200 {
		b.t.Fatalf("coverage %s/%s = %d %s", shift, path, code, body)
	}
	return asMap(b.t, body)
}

// waitCoverage waits for the row to say gap heads at version, the signal that the consumer or the command reached it.
func (b *booted) waitCoverage(shift, path string, gap, version float64) map[string]any {
	b.t.Helper()
	var row map[string]any
	eventually(b.t, fmt.Sprintf("coverage %s/%s to say gap %v at version %v", shift, path, gap, version), 60*time.Second, func() bool {
		code, _, body := b.call("GET", "/coverage/"+shift+"/"+path, "", "")
		if code != 200 {
			return false
		}
		row = asMap(b.t, body)
		return row["gap_heads"] == gap && row["version"] == version
	})
	return row
}

// A flow through the booted api over real Postgres and Kafka: the producer's real examples go onto its topic, the
// consumer copies them, a roster is assigned and published, and the coverage and the events of the gap follow plan and
// roster in order. A redelivery and a stale version change nothing; a plan with no scheduled shift is only listed; a
// message that breaks the contract goes to the dead-letter topic.
func TestTheCoverageFollowsThePlansAndTheRosterThroughKafkaAndPostgres(t *testing.T) {
	kafkatest.EnsureTopic(t, planTopic)
	kafkatest.EnsureTopic(t, planDLQTopic)
	kafkatest.BootstrapGroupCoordinator(t)
	run := fmt.Sprintf("r%d", time.Now().UnixNano())
	group := "coverage-flow-" + run
	r := newRoster(t, map[string]string{"LABOUR_PLAN_CONSUMER_GROUP": group})
	pool := r.outboxPool()
	for _, id := range []string{"EMP-1", "EMP-2"} {
		r.call2(t, "POST", "/work-profiles/"+id+"/qualifications", "q-"+id, `{"name":"PICK","valid_from":"2026-01-01"}`, 201)
	}
	// The group starts at the earliest offset, so it first reads what earlier runs left on the shared topic: wait until it
	// has committed past all of it, then until the outbox is drained, and only then take the marks.
	end := kafkatest.EndOffset(t, planTopic)
	eventually(t, "the consumer to catch up with the topic", 90*time.Second, func() bool { return end == 0 || kafkatest.CommittedOffset(t, group, planTopic) >= end })
	eventually(t, "the outbox to drain", 60*time.Second, func() bool { return unpublished(t, pool) == 0 })
	mark := kafkatest.EndOffset(t, events.TopicEvents)
	dlqMark := kafkatest.EndOffset(t, planDLQTopic)
	applied, stale, dup, unmatched, poison := r.counter("applied"), r.counter("stale"), r.counter("duplicate"), r.counter("unmatched"), r.counter("poison")
	_, _, before := r.call("GET", "/coverage/unmatched", "", "")
	unmatchedBefore := asMap(t, before)["count"].(float64)

	// the plan requires two heads; nobody is assigned: a full gap
	r.open(t)
	kafkatest.Produce(t, planTopic, planMessage(t, "namesAScheduledShift", run+"-1", "AM-"+run, r.a, "PICK", 2, 1))
	r.waitFor("applied", applied, 1)
	if row := r.waitCoverage(r.a, "PICK", 2, 1); row["required_heads"] != 2.0 || row["required_version"] != 1.0 || row["published_heads"] != 0.0 {
		t.Fatalf("row = %v", row)
	}

	// a draft is silent; the publication counts one head
	r.call2(t, "POST", r.schedulePath+"/assignments", "a-1", fmt.Sprintf(`{"associate_id":"EMP-1","scheduled_shift_id":%q,"intended_path":"PICK"}`, r.a), 201)
	if row := r.coverageRow(r.a, "PICK"); row["draft_heads"] != 1.0 || row["published_heads"] != 0.0 || row["gap_heads"] != 2.0 || row["version"] != 2.0 {
		t.Fatalf("a draft counted or was not shown: %v", row)
	}
	r.call2(t, "POST", r.schedulePath+"/publications", "pub-1", "", 200)
	r.waitCoverage(r.a, "PICK", 1, 3)

	// an amendment closes the gap, the next one reopens it
	r.call2(t, "POST", r.schedulePath+"/assignments", "a-2", fmt.Sprintf(`{"associate_id":"EMP-2","scheduled_shift_id":%q,"intended_path":"PICK"}`, r.a), 201)
	r.waitCoverage(r.a, "PICK", 0, 4)
	r.call2(t, "POST", r.schedulePath+"/unassignments", "u-1", fmt.Sprintf(`{"associate_id":"EMP-2","scheduled_shift_id":%q}`, r.a), 200)
	r.waitCoverage(r.a, "PICK", 1, 5)

	r.redeliveries(run, stale, dup)
	r.legacyAndPoison(t, run, counters{unmatched: unmatched, poison: poison}, unmatchedBefore, dlqMark)

	assertGapEvents(t, decodeMessages(t, kafkatest.ReadFrom(t, events.TopicEvents, mark, 9, 90*time.Second)), r.a)
	eventually(t, "the outbox to drain", 30*time.Second, func() bool { return unpublished(t, pool) == 0 })
	if got := kafkatest.EndOffset(t, events.TopicEvents); got != mark+9 {
		t.Fatalf("the topic grew by %d messages, want exactly 9: a draft, a redelivery, a stale version and a legacy plan announce nothing", got-mark)
	}
}

// assertGapEvents checks the nine messages the flow caused: the coverage events in order with the gap they announce and a
// version that grows with every change of the row, among the schedule events of the roster commands.
func assertGapEvents(t *testing.T, got []wireEvent, shift string) {
	t.Helper()
	type want struct {
		typ      string
		gap, ver float64
	}
	steps := []want{
		{gapType, 2, 1}, {schedulePublishedType, 0, 0}, {associateScheduledType, 0, 0}, {gapType, 1, 3},
		{associateScheduledType, 0, 0}, {gapType, 0, 4}, {associateUnscheduledTyp, 0, 0}, {gapType, 1, 5}, {gapType, 0, 6},
	}
	for i, w := range steps {
		e := got[i]
		if e.Type != w.typ {
			t.Errorf("message %d is %s, want %s", i, e.Type, w.typ)
			continue
		}
		if w.typ != gapType {
			continue
		}
		wantKey := "WH1/" + shift + "/PICK"
		if e.Key != wantKey || e.Subject != wantKey || e.Data["gap_heads"] != w.gap || e.Data["version"] != w.ver || e.Data["scheduled_shift_id"] != shift ||
			e.Data["path_id"] != "PICK" || e.Data["site"] != "WH1" || e.DataSchema != "urn:warehouse:workforce-scheduling:events:CoverageGapDetected:v1" || e.Data["occurred_at"] != e.Time {
			t.Errorf("message %d = %+v, want gap %v at version %v keyed %s", i, e, w.gap, w.ver, wantKey)
		}
	}
}

// counters are the baselines of the outcome counters taken before the flow.
type counters struct{ unmatched, poison int }

// redeliveries sends the same id again, and an older version: nothing changes.
func (r *roster) redeliveries(run string, stale, dup int) {
	t := r.t
	kafkatest.Produce(t, planTopic, planMessage(t, "namesAScheduledShift", run+"-1", "AM-"+run, r.a, "PICK", 2, 1))
	r.waitFor("duplicate", dup, 1)
	kafkatest.Produce(t, planTopic, planMessage(t, "namesAScheduledShift", run+"-0", "AM-"+run, r.a, "PICK", 9, 1))
	r.waitFor("stale", stale, 1)
	if row := r.coverageRow(r.a, "PICK"); row["gap_heads"] != 1.0 || row["version"] != 5.0 || row["required_heads"] != 2.0 {
		t.Fatalf("a redelivery or a stale version changed the row: %v", row)
	}
}

// legacyAndPoison sends a newer plan needing one head (it closes the gap), a legacy plan (only listed) and a message
// that breaks the contract (dead-lettered).
func (r *roster) legacyAndPoison(t *testing.T, run string, base counters, unmatchedBefore float64, dlqMark int64) {
	kafkatest.Produce(t, planTopic, planMessage(t, "namesAScheduledShift", run+"-2", "AM-"+run, r.a, "PICK", 1, 2))
	r.waitCoverage(r.a, "PICK", 0, 6)
	kafkatest.Produce(t, planTopic, planMessage(t, "derivedFromTheForecast", run+"-3", "LEGACY-"+run, "", "PICK", 4, 1))
	r.waitFor("unmatched", base.unmatched, 1)
	kafkatest.Produce(t, planTopic, kafkatest.Message{Key: "k", Value: []byte(`{"not":"a cloud event"}`)})
	r.waitFor("poison", base.poison, 1)
	if code, _, body := r.call("GET", "/coverage/unmatched?limit=500", "", ""); code != 200 || asMap(t, body)["count"] != unmatchedBefore+1 {
		t.Fatalf("unmatched = %d %s, want one more than %v", code, body, unmatchedBefore)
	}
	if dead := kafkatest.ReadFrom(t, planDLQTopic, dlqMark, 1, 60*time.Second); string(dead[0].Value) != `{"not":"a cloud event"}` {
		t.Fatalf("dead letter = %s", dead[0].Value)
	}
}

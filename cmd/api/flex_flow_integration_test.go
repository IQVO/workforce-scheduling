//go:build integration

package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
)

const (
	flexOpenedType   = "com.warehouse.wms.workforce-scheduling.flexoffer.FlexOfferOpened"
	flexAcceptedType = "com.warehouse.wms.workforce-scheduling.flexoffer.FlexOfferAccepted"
	flexClosedType   = "com.warehouse.wms.workforce-scheduling.flexoffer.FlexOfferClosed"
)

// A flow through the booted api over real Postgres and Kafka: the producer's real plan opens a gap of two, a VET is offered over it,
// an associate takes a head through the rules of the roster (and is on the published schedule), taking it again is a replay, and a
// new plan that the roster already meets closes the offer in the unit of work of the consumer. The events of the key of the
// coverage row, which share one partition, arrive in the order things happened, and no event names an associate.
func TestAFlexOfferFillsAGapAndIsClosedByThePlanThroughKafkaAndPostgres(t *testing.T) {
	kafkatest.EnsureTopic(t, planTopic)
	kafkatest.EnsureTopic(t, planDLQTopic)
	kafkatest.BootstrapGroupCoordinator(t)
	run := fmt.Sprintf("f%d", time.Now().UnixNano())
	group := "flex-flow-" + run
	r := newRoster(t, map[string]string{"LABOUR_PLAN_CONSUMER_GROUP": group})
	pool := r.outboxPool()
	for _, id := range []string{"EMP-1", "EMP-2"} {
		r.call2(t, "POST", "/work-profiles/"+id+"/qualifications", "q-"+id, `{"name":"PICK","valid_from":"2026-01-01"}`, 201)
	}
	end := kafkatest.EndOffset(t, planTopic)
	eventually(t, "the consumer to catch up with the topic", 90*time.Second, func() bool { return end == 0 || kafkatest.CommittedOffset(t, group, planTopic) >= end })
	eventually(t, "the outbox to drain", 60*time.Second, func() bool { return unpublished(t, pool) == 0 })
	mark := kafkatest.EndOffset(t, events.TopicEvents)
	applied := r.counter("applied")

	r.open(t)
	kafkatest.Produce(t, planTopic, planMessage(t, "namesAScheduledShift", run+"-1", "AM-"+run, r.a, "PICK", 3, 1))
	r.waitFor("applied", applied, 1)
	r.waitCoverage(r.a, "PICK", 3, 1)
	r.call2(t, "POST", r.schedulePath+"/assignments", "a-1", fmt.Sprintf(`{"associate_id":"EMP-1","scheduled_shift_id":%q,"intended_path":"PICK"}`, r.a), 201)
	r.call2(t, "POST", r.schedulePath+"/publications", "pub-1", "", 200)
	r.waitCoverage(r.a, "PICK", 2, 3)

	now := time.Now().UTC().Truncate(time.Minute)
	offerBody := fmt.Sprintf(`{"scheduled_shift_id":%q,"path":"PICK","kind":"VET","heads_offered":2,"opens_at":%q,"closes_at":%q,"reason_code":"UNDERSTAFFED"}`,
		r.a, now.Add(-time.Hour).Format(time.RFC3339), now.Add(24*time.Hour).Format(time.RFC3339))
	over := asMap(t, r.call2(t, "POST", "/sites/WH1/flex-offers", "fo-1", strings.Replace(offerBody, `"heads_offered":2`, `"heads_offered":3`, 1), 409))
	flexHas(t, "heads above the gap", over, map[string]any{"type": problemBase + "flex-heads-above-coverage"})
	offer := asMap(t, r.call2(t, "POST", "/sites/WH1/flex-offers", "fo-2", offerBody, 201))
	id := offer["id"].(string)
	flexHas(t, "offer", offer, map[string]any{"state": "OPEN", "version": 1.0, "heads_accepted": 0.0})
	accept := `{"associate_id":"EMP-2"}`
	got := asMap(t, r.call2(t, "POST", "/flex-offers/"+id+"/acceptances", "ac-1", accept, 201))
	flexHas(t, "acceptance", got, map[string]any{"heads_accepted": 1.0, "version": 2.0, "replayed": false})
	r.waitCoverage(r.a, "PICK", 1, 4)
	flexHas(t, "replay", asMap(t, r.call2(t, "POST", "/flex-offers/"+id+"/acceptances", "ac-2", accept, 200)), map[string]any{"replayed": true, "version": 2.0})
	refused := asMap(t, r.call2(t, "POST", "/flex-offers/"+id+"/acceptances", "ac-3", `{"associate_id":"EMP-1"}`, 409))
	flexHas(t, "an associate who is on the shift", refused, map[string]any{"type": problemBase + "already-assigned"})
	// a plan that the roster already meets: the consumer closes the offer in its own unit of work
	kafkatest.Produce(t, planTopic, planMessage(t, "namesAScheduledShift", run+"-2", "AM-"+run, r.a, "PICK", 2, 2))
	eventually(t, "the offer to be closed by the plan", 60*time.Second, func() bool {
		code, _, body := r.call("GET", "/flex-offers/"+id, "", "")
		return code == 200 && asMap(t, body)["state"] == "CLOSED"
	})
	closed := asMap(t, r.call2(t, "GET", "/flex-offers/"+id, "", "", 200))
	flexHas(t, "closed offer", closed, map[string]any{"close_reason": "GAP_CLOSED", "version": 3.0, "heads_accepted": 1.0})
	late := asMap(t, r.call2(t, "POST", "/flex-offers/"+id+"/acceptances", "ac-4", `{"associate_id":"EMP-1"}`, 409))
	flexHas(t, "a closed offer", late, map[string]any{"type": problemBase + "flex-offer-not-open"})

	assertFlexTopic(t, r, pool, mark, id)
}

// assertFlexEvent checks the envelope and the payload of a flex offer event: exactly its fields, no associate, subject and key.
func assertFlexEvent(t *testing.T, e wireEvent, id, key string) {
	t.Helper()
	d := e.Data
	name := e.Type[strings.LastIndex(e.Type, ".")+1:]
	n := 9
	if name == "FlexOfferClosed" {
		n = 10
	}
	have := fmt.Sprint(e.Subject, e.SpecVersion, e.Source, e.DataSchema, d["flex_offer_id"], d["site"], d["path"], d["kind"], d["heads_offered"], d["occurred_at"], len(d))
	want := fmt.Sprint(key, "1.0", "/warehouse/workforce-scheduling", "urn:warehouse:workforce-scheduling:events:"+name+":v1", id, "WH1", "PICK", "VET", 2.0, e.Time, n)
	if have != want {
		t.Errorf("%s = %+v, want %s", name, e, want)
	}
	for k := range d {
		if strings.Contains(k, "associate") {
			t.Errorf("%s names an associate: %v", name, d)
		}
	}
	wantData := map[string]map[string]any{
		"FlexOfferOpened":   {"heads_accepted": 0.0, "version": 1.0},
		"FlexOfferAccepted": {"heads_accepted": 1.0, "version": 2.0},
		"FlexOfferClosed":   {"heads_accepted": 1.0, "version": 3.0, "reason": "GAP_CLOSED"},
	}[name]
	for k, v := range wantData {
		if d[k] != v {
			t.Errorf("%s: %s = %v, want %v", name, k, d[k], v)
		}
	}
}

// assertFlexTopic reads what the flow put on the topic: the key of the coverage row shares one partition, so its events are in the
// order things happened, and a refusal, a replay and a read announce nothing.
func assertFlexTopic(t *testing.T, r *roster, pool *pgxpool.Pool, mark int64, id string) {
	t.Helper()
	// the key of the coverage row shares one partition, so its events are in the order things happened
	want := []string{gapType, gapType, flexOpenedType, gapType, flexAcceptedType, gapType, flexClosedType}
	const evaluations = 4 // one CoverageEvaluated for each change of the heads, kept apart from the gap and flex events below
	all := decodeMessages(t, kafkatest.ReadFrom(t, events.TopicEvents, mark, 10+evaluations, 90*time.Second))
	eventually(t, "the outbox to drain", 30*time.Second, func() bool { return unpublished(t, pool) == 0 })
	if end := kafkatest.EndOffset(t, events.TopicEvents); end != mark+10+evaluations {
		t.Fatalf("the topic grew by %d messages, want 14: a refusal, a replay and a read announce nothing", end-mark)
	}
	key := "WH1/" + r.a + "/PICK"
	var types []string
	evaluated := 0
	for _, e := range all {
		if e.Key != key {
			continue
		}
		if e.Type == evaluatedType {
			evaluated++
			continue
		}
		types = append(types, e.Type)
		if strings.Contains(e.Type, "flexoffer") {
			assertFlexEvent(t, e, id, key)
		}
	}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("events of %s = %v, want %v", key, types, want)
	}
	if evaluated != evaluations {
		t.Fatalf("%s carries %d CoverageEvaluated, want %d", key, evaluated, evaluations)
	}
}

// flexHas fails the test unless every field of want is in got with the value given.
func flexHas(t *testing.T, what string, got, want map[string]any) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %s = %v, want %v in %v", what, k, got[k], v, got)
		}
	}
}

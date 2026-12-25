package events_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

const timeOffSubject = "WH1/A-1001"

// timeOffApproved drives a real request through its approval and returns what it raised: five days off from the 28th of
// December, approved on the 21st at nine.
func timeOffApproved(t *testing.T) timeoff.TimeOffApproved {
	t.Helper()
	w, err := timeoff.InstantWindow(time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC))
	check(t, err)
	r, err := timeoff.Submit("0194f3c2-7b1a-7c3e-8a5e-1234567890ab", "WH1", "A-1001", w, timeoff.ReasonAnnualLeave, time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC))
	check(t, err)
	check(t, r.Approve(timeoff.Facts{}, time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)))
	return r.PullEvents()[0].(timeoff.TimeOffApproved)
}

// The event, encoded from a real request, is the golden envelope: the topic, the key and subject (site/associate_id), the
// type with the timeoff entity, the attributes and the data.
func TestTimeOffApprovedEnvelopeGoldenFile(t *testing.T) {
	m, err := encoderWithID(goldenIDs["time_off_approved"]).Encode(context.Background(), timeOffApproved(t))
	check(t, err)
	golden(t, "time_off_approved", m.Value)
	if m.Topic != "warehouse.workforce-scheduling.events" || string(m.Key) != timeOffSubject || m.EventID != goldenIDs["time_off_approved"] {
		t.Fatalf("topic %q key %q id %q", m.Topic, m.Key, m.EventID)
	}
	if want := "com.warehouse.wms.workforce-scheduling.timeoff.TimeOffApproved"; m.EventType != want {
		t.Fatalf("type = %q, want %q", m.EventType, want)
	}
	if len(m.Headers) != 1 || m.Headers[0].Key != "content-type" {
		t.Fatalf("headers = %+v, want only the content type", m.Headers)
	}
}

// The payload is exactly the eight fields of the contract, with no free text and nothing about the associate but the id.
func TestTheTimeOffPayloadHasExactlyTheDocumentedFields(t *testing.T) {
	m, err := fixedEncoder().Encode(context.Background(), timeOffApproved(t))
	check(t, err)
	var env struct {
		Data map[string]any `json:"data"`
	}
	check(t, json.Unmarshal(m.Value, &env))
	want := map[string]any{
		"site": "WH1", "time_off_id": "0194f3c2-7b1a-7c3e-8a5e-1234567890ab", "associate_id": "A-1001", "from": "2026-12-28T00:00:00Z",
		"to": "2027-01-02T00:00:00Z", "reason_code": "ANNUAL_LEAVE", "version": float64(2), "occurred_at": "2026-12-21T09:00:00Z",
	}
	if len(env.Data) != len(want) {
		t.Fatalf("data = %v", env.Data)
	}
	for k, v := range want {
		if env.Data[k] != v {
			t.Errorf("data[%s] = %v, want %v", k, env.Data[k], v)
		}
	}
}

// An event of no site or no associate has no subject: the envelope refuses it, instead of publishing it under another key.
func TestATimeOffEventOfAnInvalidKeyIsRefused(t *testing.T) {
	ok := timeOffApproved(t)
	for name, mutate := range map[string]func(*timeoff.TimeOffApproved){
		"no site":               func(e *timeoff.TimeOffApproved) { e.Site = "" },
		"untrimmed site":        func(e *timeoff.TimeOffApproved) { e.Site = " WH1" },
		"no associate":          func(e *timeoff.TimeOffApproved) { e.AssociateId = "" },
		"an associate with NUL": func(e *timeoff.TimeOffApproved) { e.AssociateId = "A\x00" },
	} {
		ev := ok
		mutate(&ev)
		if _, err := fixedEncoder().Encode(context.Background(), ev); err == nil {
			t.Errorf("%s: the event was encoded", name)
		}
	}
}

// The payload carries the instants in UTC whatever zone they were built in.
func TestTheTimeOffPayloadKeepsTheInstantsInUTC(t *testing.T) {
	ev := timeOffApproved(t)
	zone := time.FixedZone("far", -3*3600)
	ev.From, ev.To, ev.OccurredAt = ev.From.In(zone), ev.To.In(zone), time.Date(2026, 12, 21, 6, 0, 0, 123456000, zone)
	m, err := fixedEncoder().Encode(context.Background(), ev)
	check(t, err)
	var env struct {
		Time string         `json:"time"`
		Data map[string]any `json:"data"`
	}
	check(t, json.Unmarshal(m.Value, &env))
	if env.Data["from"] != "2026-12-28T00:00:00Z" || env.Data["to"] != "2027-01-02T00:00:00Z" || env.Data["occurred_at"] != "2026-12-21T09:00:00.123456Z" || env.Time != "2026-12-21T09:00:00.123456Z" {
		t.Fatalf("data = %v, time = %s", env.Data, env.Time)
	}
}

// The schema of the time off event is not vacuous: a payload that loses a field, has a code outside the closed list, a
// version below the first approval, a bad id or the wrong type or schema is refused.
func TestTheAsyncAPISchemaRefusesABrokenTimeOffPayload(t *testing.T) {
	spec := loadAsyncSpec(t)
	m, err := fixedEncoder().Encode(context.Background(), timeOffApproved(t))
	check(t, err)
	mutate := func(f func(env, data map[string]any)) any {
		v := asJSONValue(t, m.Value).(map[string]any)
		f(v, v["data"].(map[string]any))
		return v
	}
	valid := validator(t, spec, "TimeOffApprovedEvent")
	if err := valid(asJSONValue(t, m.Value)); err != nil {
		t.Fatalf("the encoded event is refused: %v", err)
	}
	set := func(key string, v any) any { return mutate(func(_, d map[string]any) { d[key] = v }) }
	drop := func(key string) any { return mutate(func(_, d map[string]any) { delete(d, key) }) }
	broken := map[string]any{
		"no site": drop("site"), "no time_off_id": drop("time_off_id"), "no associate_id": drop("associate_id"), "no from": drop("from"), "no to": drop("to"),
		"no reason_code": drop("reason_code"), "no version": drop("version"), "no occurred_at": drop("occurred_at"),
		"a reason of free text": set("reason_code", "knee surgery"), "a reason in lower case": set("reason_code", "other"), "a reason of no code": set("reason_code", ""),
		"version 1": set("version", 1), "version as text": set("version", "2"), "an id that is no uuid": set("time_off_id", "nope"),
		"an id of version 4": set("time_off_id", "0194f3c2-7b1a-4c3e-8a5e-1234567890ab"), "an empty associate": set("associate_id", ""),
		"an associate of 65": set("associate_id", strings.Repeat("a", 65)), "an empty site": set("site", ""),
		"another type": mutate(func(e, _ map[string]any) {
			e["type"] = "com.warehouse.wms.workforce-scheduling.schedule.TimeOffApproved"
		}),
		"foreign schema": mutate(func(e, _ map[string]any) {
			e["dataschema"] = "urn:warehouse:workforce-scheduling:events:TimeOffApproved:v2"
		}),
		"no subject": mutate(func(e, _ map[string]any) { delete(e, "subject") }),
	}
	for name, v := range broken {
		if err := valid(v); err == nil {
			t.Errorf("%s: the schema accepted a broken payload", name)
		}
	}
	for _, code := range []string{"ANNUAL_LEAVE", "PERSONAL", "FAMILY", "PUBLIC_DUTY", "STUDY", "UNPAID", "OTHER"} {
		if err := valid(set("reason_code", code)); err != nil {
			t.Errorf("%s is refused: %v", code, err)
		}
	}
	for _, r := range timeoff.Reasons() { // the list of the schema is the list of the domain
		if err := valid(set("reason_code", r.String())); err != nil {
			t.Errorf("the domain reason %s is refused by the schema: %v", r, err)
		}
	}
}

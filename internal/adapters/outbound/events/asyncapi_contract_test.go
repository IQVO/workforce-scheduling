package events_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// everyKindOfEvent builds the events the domain raises from real aggregates: a schedule with breaks
// at a negative offset, a one-off shift in UTC without breaks, a reschedule that drops the breaks,
// and a cancel; then a qualification granted with a window and one that does not expire, a renewal and
// a revoke; and the roster of a site published, amended late and amended again.
func everyKindOfEvent(t *testing.T) []calendar.Event {
	t.Helper()
	s := nightShift(t)
	out := s.PullEvents()
	start := out[0].(calendar.ShiftScheduled).Start
	check(t, s.Reschedule(raisedAt.Add(time.Hour), calendar.Window{Start: start.Add(time.Hour), End: start.Add(9 * time.Hour)}, nil))
	check(t, s.Cancel(raisedAt.Add(2*time.Hour), reasonCode(t)))
	out = append(out, s.PullEvents()...)

	site, err := shared.NewSiteCode("WH2")
	check(t, err)
	code, err := shared.NewShiftCode("EXTRA")
	check(t, err)
	date, err := shared.ParseLocalDate("2026-12-22")
	check(t, err)
	id, err := shared.NewScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-1234567890ac")
	check(t, err)
	oneOff, err := calendar.DeclareShift(raisedAt, id, site, date, code, calendar.Window{
		Start: time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 22, 16, 0, 0, 0, time.UTC),
	}, nil)
	check(t, err)
	out = append(out, oneOff.PullEvents()...)
	for _, ev := range qualificationEvents(t) {
		out = append(out, ev)
	}
	for _, ev := range scheduleEvents(t) {
		out = append(out, ev)
	}
	out = append(out, initiatedPublication(t))
	for _, ev := range coverageEvents(t) {
		out = append(out, ev)
	}
	for _, ev := range adherenceEvents(t) {
		out = append(out, ev)
	}
	for _, ev := range flexRaised(t) {
		out = append(out, ev)
	}
	out = append(out, flexGapClosed(t))
	return out
}

// Every event the domain can raise, encoded, is a valid message of the spec: the envelope and `data`
// satisfy the schema the spec publishes for its type.
func TestEncodedEventsSatisfyTheAsyncAPISchemas(t *testing.T) {
	spec := loadAsyncSpec(t)
	evs := everyKindOfEvent(t)
	// changed because: the flex offers add five events (an opening, two heads, a fill and a closure by the gap) to the fixtures
	if len(evs) != 23 {
		t.Fatalf("fixtures raised %d events, want a schedule, a reschedule, a cancel, a one-off schedule, two grants, a renewal, a revoke, five roster events, a publication by an agent, two coverage events, two adherence events and five flex offer events", len(evs))
	}
	for _, ev := range evs {
		m, err := events.Encoder{}.Encode(context.Background(), ev)
		check(t, err)
		if err := validator(t, spec, ev.EventName()+"Event")(asJSONValue(t, m.Value)); err != nil {
			t.Errorf("%s does not satisfy the spec: %v\n%s", ev.EventName(), err, m.Value)
		}
	}
}

// The validator is not vacuous: a payload that loses a required field, carries a wrong constant or a
// wrong type is refused.
func TestTheAsyncAPISchemasRefuseABrokenPayload(t *testing.T) {
	spec := loadAsyncSpec(t)
	m, err := events.Encoder{}.Encode(context.Background(), everyKindOfEvent(t)[0])
	check(t, err)
	valid := validator(t, spec, "ShiftScheduledEvent")
	mutate := func(f func(env, data map[string]any)) any {
		v := asJSONValue(t, m.Value).(map[string]any)
		f(v, v["data"].(map[string]any))
		return v
	}
	for name, v := range map[string]any{
		"no shift id":        mutate(func(_, d map[string]any) { delete(d, "scheduled_shift_id") }),
		"version as text":    mutate(func(_, d map[string]any) { d["version"] = "2" }),
		"no breaks list":     mutate(func(_, d map[string]any) { delete(d, "breaks") }),
		"break without paid": mutate(func(_, d map[string]any) { d["breaks"] = []any{map[string]any{"offset_minutes": 1, "minutes": 5}} }),
		"foreign type":       mutate(func(e, _ map[string]any) { e["type"] = "com.warehouse.wms.workforce-scheduling.shift.Other" }),
		"foreign source":     mutate(func(e, _ map[string]any) { e["source"] = "/warehouse/other" }),
		"version 1.1":        mutate(func(e, _ map[string]any) { e["specversion"] = "1.1" }),
		"no subject":         mutate(func(e, _ map[string]any) { delete(e, "subject") }),
		"foreign schema": mutate(func(e, _ map[string]any) {
			e["dataschema"] = "urn:warehouse:workforce-scheduling:events:ShiftScheduled:v2"
		}),
	} {
		if err := valid(v); err == nil {
			t.Errorf("%s: the schema accepted a broken payload", name)
		}
	}
	if err := valid(asJSONValue(t, m.Value)); err != nil {
		t.Fatalf("the unbroken payload is refused: %v", err)
	}
}

// The spec lists exactly the events the domain can raise, all on the one integration topic, and each
// message's constants are the ones the CloudEvents helper builds.
func TestAsyncAPIListsExactlyTheEventsTheDomainRaises(t *testing.T) {
	spec := loadAsyncSpec(t)
	if got, want := specMessages(spec), events.EncodedEventNames(); !reflect.DeepEqual(got, want) {
		t.Fatalf("spec messages %v, encoded events %v", got, want)
	}
	if got, want := specMessages(spec), domainEventNames(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("spec messages %v, domain events %v", got, want)
	}
	own := ownChannels(spec)
	if len(own) != 1 {
		t.Fatalf("channels this service writes = %v, want the one integration topic (a channel whose messages are all tagged consumed is another context's)", own)
	}
	for _, id := range own {
		ch := spec.Channels[id]
		if ch.Address != events.TopicEvents {
			t.Fatalf("channel address %q, want %q", ch.Address, events.TopicEvents)
		}
		var onChannel []string
		for name := range ch.Messages {
			onChannel = append(onChannel, name)
		}
		sort.Strings(onChannel)
		if !reflect.DeepEqual(onChannel, events.EncodedEventNames()) {
			t.Fatalf("channel carries %v", onChannel)
		}
	}
	// The entity of each event is written here and not read from the encoder, so a wrong one in either fails.
	entity := map[string]string{
		"ShiftScheduled": "shift", "ShiftCancelled": "shift", "QualificationGranted": "associate", "QualificationRevoked": "associate",
		"WorkRulePolicyChanged": "workrulepolicy", "SchedulePublished": "schedule", "AssociateScheduled": "schedule", "AssociateUnscheduled": "schedule", "CoverageGapDetected": "coverage", "CoverageEvaluated": "coverage", "ScheduleAdherenceMissed": "adherence", "TimeOffApproved": "timeoff",
		"FlexOfferOpened": "flexoffer", "FlexOfferAccepted": "flexoffer", "FlexOfferClosed": "flexoffer",
	}
	for _, name := range events.EncodedEventNames() {
		env, ok := spec.Components.Schemas[name+"Event"].(map[string]any)
		if !ok {
			t.Fatalf("no schema %sEvent", name)
		}
		props := env["properties"].(map[string]any)
		for attr, want := range map[string]string{
			"type": cloudevents.Type(entity[name], name), "source": cloudevents.Source,
			"dataschema":      cloudevents.DataSchema(cloudevents.StreamEvents, name, events.SchemaVersion),
			"datacontenttype": cloudevents.DataContentType, "specversion": cloudevents.SpecVersion,
		} {
			if got := props[attr].(map[string]any)["const"]; got != want {
				t.Errorf("%s.%s const = %v, the helper builds %q", name, attr, got, want)
			}
		}
	}
}

// Every example of the spec is exactly what the encoder writes for the event it shows (the golden
// files): the published examples cannot drift from the wire.
func TestAsyncAPIExamplesAreTheGoldenEnvelopes(t *testing.T) {
	spec := loadAsyncSpec(t)
	golden := map[string]string{
		"ShiftScheduled/scheduled": "shift_scheduled", "ShiftScheduled/rescheduled": "shift_rescheduled", "ShiftCancelled/cancelled": "shift_cancelled",
		"QualificationGranted/granted": "qualification_granted", "QualificationGranted/no-expiry": "qualification_granted_no_expiry",
		"QualificationGranted/renewed": "qualification_renewed", "QualificationRevoked/revoked": "qualification_revoked",
		"WorkRulePolicyChanged/defined": "work_rules_defined", "WorkRulePolicyChanged/changed": "work_rules_changed", "WorkRulePolicyChanged/with-regular-shift": "work_rules_regular_shift",
		"CoverageEvaluated/partly-covered": "coverage_evaluated_partial", "CoverageEvaluated/fully-covered": "coverage_evaluated_covered",
		"SchedulePublished/published": "schedule_published", "SchedulePublished/published-by-agent": "schedule_published_by_agent", "AssociateScheduled/scheduled": "associate_scheduled",
		"AssociateScheduled/late": "associate_scheduled_late", "AssociateUnscheduled/unscheduled": "associate_unscheduled",
		"CoverageGapDetected/opened": "coverage_gap_opened", "CoverageGapDetected/closed": "coverage_gap_closed",
		"ScheduleAdherenceMissed/late": "adherence_missed_late", "ScheduleAdherenceMissed/no-show": "adherence_missed_no_show",
		"TimeOffApproved/annual-leave": "time_off_approved",
		"FlexOfferOpened/vet-opened":   "flex_offer_opened", "FlexOfferAccepted/head-accepted": "flex_offer_accepted", "FlexOfferClosed/filled": "flex_offer_filled", "FlexOfferClosed/gap-closed": "flex_offer_gap_closed",
	}
	seen := 0
	for name, msg := range spec.Components.Messages {
		for _, ex := range msg.Examples {
			file, ok := golden[name+"/"+ex.Name]
			if !ok {
				t.Errorf("example %s/%s has no golden file", name, ex.Name)
				continue
			}
			raw, err := os.ReadFile("testdata/" + file + ".golden.json")
			check(t, err)
			want, _ := json.Marshal(asJSONValue(t, raw))
			got, _ := json.Marshal(ex.Payload)
			if string(got) != string(want) {
				t.Errorf("example %s/%s differs from %s\n spec:   %s\n golden: %s", name, ex.Name, file, got, want)
			}
			seen++
		}
	}
	if seen != len(golden) {
		t.Fatalf("checked %d examples, want %d", seen, len(golden))
	}
}

// Every key the encoder emits, in the envelope, in `data` and in each break, is declared in the
// schemas of the spec, and every required key is emitted. A payload struct that gains a field fails here
// until the spec declares it.
func TestEveryKeyTheEncoderEmitsIsDeclaredInTheSchemas(t *testing.T) {
	spec := loadAsyncSpec(t)
	for _, ev := range everyKindOfEvent(t) {
		m, err := events.Encoder{}.Encode(context.Background(), ev)
		check(t, err)
		env := asJSONValue(t, m.Value).(map[string]any)
		name := ev.EventName()
		assertKeysAgree(t, name+" envelope", schemaOf(t, spec, name+"Event"), env)
		data := env["data"].(map[string]any)
		assertKeysAgree(t, name+" data", schemaOf(t, spec, name+"Data"), data)
		if breaks, ok := data["breaks"].([]any); ok {
			for i, b := range breaks {
				assertKeysAgree(t, fmt.Sprintf("%s break %d", name, i), schemaOf(t, spec, "PlannedBreak"), b.(map[string]any))
			}
		}
	}
}

// Every message of the spec declares the Kafka headers, and the headers of an encoded message (with a
// trace in the context) satisfy that schema; the schema names exactly the headers the encoder can emit and
// pins the content type to the one the CloudEvents helper writes.
func TestTheMessagesDeclareTheKafkaHeadersTheEncoderWrites(t *testing.T) {
	spec := loadAsyncSpec(t)
	// changed because: the evaluated coverage adds one message
	if len(specMessages(spec)) != 15 {
		t.Fatalf("messages raised = %d", len(specMessages(spec)))
	}
	assertRaisedMessagesDeclareTheHeaders(t, spec)
	hdrSchema := schemaOf(t, spec, "EventHeaders")
	props := hdrSchema["properties"].(map[string]any)
	if got, want := keysOf(props), []string{"content-type", "traceparent", "tracestate"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("declared headers %v, want %v", got, want)
	}
	if c := props["content-type"].(map[string]any)["const"]; c != cloudevents.MediaType {
		t.Fatalf("content-type const = %v, the helper writes %q", c, cloudevents.MediaType)
	}
	if got := stringsOf(t, hdrSchema["required"]); !reflect.DeepEqual(got, []string{"content-type"}) {
		t.Fatalf("required headers = %v: only content-type is always present", got)
	}

	prev := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(prev) })
	tid, _ := trace.TraceIDFromHex("0af7651916cd43dd8448eb211c80319c")
	sid, _ := trace.SpanIDFromHex("b7ad6b7169203331")
	state, err := trace.ParseTraceState("vendor=on")
	check(t, err)
	traced := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled, TraceState: state,
	}))
	valid := validator(t, spec, "EventHeaders")
	for label, ctx := range map[string]context.Context{"with a trace": traced, "without one": context.Background()} {
		m, err := events.Encoder{}.Encode(ctx, everyKindOfEvent(t)[0])
		check(t, err)
		sent := map[string]any{}
		for _, h := range m.Headers {
			sent[h.Key] = h.Value
		}
		if err := valid(sent); err != nil {
			t.Errorf("headers %s do not satisfy the spec: %v (%v)", label, err, sent)
		}
		for _, k := range keysOf(sent) {
			if _, ok := props[k]; !ok {
				t.Errorf("headers %s: %q is sent and not declared", label, k)
			}
		}
	}
	if err := valid(map[string]any{"content-type": "application/json"}); err == nil {
		t.Error("the headers schema accepts another content type")
	}
	if err := valid(map[string]any{"traceparent": "x"}); err == nil {
		t.Error("the headers schema accepts headers without a content type")
	}
}

// The examples of the spec carry distinct event ids: two different events never share one.
func TestAsyncAPIExamplesCarryDistinctEventIds(t *testing.T) {
	spec := loadAsyncSpec(t)
	seen := map[string]string{}
	for name, msg := range spec.Components.Messages {
		for _, ex := range msg.Examples {
			id, _ := ex.Payload["id"].(string)
			if id == "" {
				t.Errorf("example %s/%s has no id", name, ex.Name)
			}
			if other, dup := seen[id]; dup {
				t.Errorf("example %s/%s repeats the event id %s of %s", name, ex.Name, id, other)
			}
			seen[id] = name + "/" + ex.Name
		}
	}
	// changed because: the optional regular shift adds one example of WorkRulePolicyChanged and the evaluated coverage two
	if len(seen) != 26 {
		t.Fatalf("checked %d example ids, want 26", len(seen))
	}
}

// assertRaisedMessagesDeclareTheHeaders: every message this service raises references EventHeaders. The headers of a
// consumed message are its producer's.
func assertRaisedMessagesDeclareTheHeaders(t *testing.T, spec asyncSpec) {
	t.Helper()
	for name, msg := range spec.Components.Messages {
		if consumedMessage(spec, name) {
			continue
		}
		if msg.Headers["$ref"] != "#/components/schemas/EventHeaders" {
			t.Errorf("message %s declares headers %v, want a reference to EventHeaders", name, msg.Headers)
		}
	}
}

package events_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"gopkg.in/yaml.v3"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// asyncSpec is the slice of apis/asyncapi.yaml these tests read: the channel, its messages and the
// schemas, kept as plain maps so they can be handed to a JSON Schema validator.
type asyncSpec struct {
	Channels map[string]struct {
		Address  string                       `yaml:"address"`
		Messages map[string]map[string]string `yaml:"messages"`
	} `yaml:"channels"`
	Components struct {
		Messages map[string]struct {
			Headers  map[string]string `yaml:"headers"`
			Payload  map[string]string `yaml:"payload"`
			Examples []struct {
				Name    string         `yaml:"name"`
				Payload map[string]any `yaml:"payload"`
			} `yaml:"examples"`
		} `yaml:"messages"`
		Schemas map[string]any `yaml:"schemas"`
	} `yaml:"components"`
}

func loadAsyncSpec(t *testing.T) asyncSpec {
	t.Helper()
	raw, err := os.ReadFile("../../../../apis/asyncapi.yaml")
	check(t, err)
	var s asyncSpec
	check(t, yaml.Unmarshal(raw, &s))
	return s
}

// rewriteRefs points every `#/components/schemas/X` at `#/$defs/X`, so the schemas can be validated
// as a standalone JSON Schema document.
func rewriteRefs(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if s, ok := val.(string); ok && k == "$ref" {
				val = strings.Replace(s, "#/components/schemas/", "#/$defs/", 1)
			}
			out[k] = rewriteRefs(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = rewriteRefs(val)
		}
		return out
	}
	return v
}

// validator returns the check of a payload against components/schemas/<schema> of the spec.
func validator(t *testing.T, spec asyncSpec, schema string) func(any) error {
	t.Helper()
	doc := map[string]any{"$schema": "https://json-schema.org/draft/2020-12/schema", "$ref": "#/$defs/" + schema, "$defs": rewriteRefs(spec.Components.Schemas)}
	raw, err := json.Marshal(doc)
	check(t, err)
	var s jsonschema.Schema
	check(t, json.Unmarshal(raw, &s))
	resolved, err := s.Resolve(nil)
	check(t, err)
	return resolved.Validate
}

func asJSONValue(t *testing.T, raw []byte) any {
	t.Helper()
	var v any
	check(t, json.Unmarshal(raw, &v))
	return v
}

// The spec's message names, in the order of the domain's event names.
func specMessages(spec asyncSpec) []string {
	var names []string
	for name := range spec.Components.Messages {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// everyKindOfEvent builds the events the domain raises from real aggregates: a schedule with breaks
// at a negative offset, a one-off shift in UTC without breaks, a reschedule that drops the breaks,
// and a cancel; then a qualification granted with a window and one that does not expire, a renewal and
// a revoke.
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
	return out
}

// Every event the domain can raise, encoded, is a valid message of the spec: the envelope and `data`
// satisfy the schema the spec publishes for its type.
func TestEncodedEventsSatisfyTheAsyncAPISchemas(t *testing.T) {
	spec := loadAsyncSpec(t)
	evs := everyKindOfEvent(t)
	if len(evs) != 8 {
		t.Fatalf("fixtures raised %d events, want a schedule, a reschedule, a cancel, a one-off schedule, two grants, a renewal and a revoke", len(evs))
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
	if len(spec.Channels) != 1 {
		t.Fatalf("channels = %d, want the one integration topic", len(spec.Channels))
	}
	for _, ch := range spec.Channels {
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
		"WorkRulePolicyChanged": "work-rule-policy",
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
		"WorkRulePolicyChanged/defined": "work_rules_defined", "WorkRulePolicyChanged/changed": "work_rules_changed",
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

// schemaOf resolves a `#/components/schemas/<name>` reference (or a bare schema name) to its schema.
func schemaOf(t *testing.T, spec asyncSpec, ref string) map[string]any {
	t.Helper()
	name := strings.TrimPrefix(ref, "#/components/schemas/")
	s, ok := spec.Components.Schemas[name].(map[string]any)
	if !ok {
		t.Fatalf("schema %q is not in the spec", name)
	}
	return s
}

func keysOf(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func stringsOf(t *testing.T, v any) []string {
	t.Helper()
	var out []string
	for _, e := range v.([]any) {
		out = append(out, e.(string))
	}
	sort.Strings(out)
	return out
}

// keyProblems checks one emitted object against its schema: every key emitted is declared in
// `properties` (a field added to a payload must be added to the contract), and every `required` key
// is emitted (a required field is never left out). The schemas stay open to additive fields on purpose:
// no additionalProperties: false, so the check is here and not in the schema.
func keyProblems(t *testing.T, schema map[string]any, emitted map[string]any) []string {
	t.Helper()
	var out []string
	props, _ := schema["properties"].(map[string]any)
	for _, k := range keysOf(emitted) {
		if _, ok := props[k]; !ok {
			out = append(out, fmt.Sprintf("the encoder emits %q, which the schema does not declare (declared: %v)", k, keysOf(props)))
		}
	}
	if req, ok := schema["required"]; ok {
		for _, k := range stringsOf(t, req) {
			if _, ok := emitted[k]; !ok {
				out = append(out, fmt.Sprintf("%q is required by the schema and not emitted (emitted: %v)", k, keysOf(emitted)))
			}
		}
	}
	if _, closed := schema["additionalProperties"]; closed {
		out = append(out, "additionalProperties is set: the contract must stay open to additive fields")
	}
	return out
}

func assertKeysAgree(t *testing.T, where string, schema map[string]any, emitted map[string]any) {
	t.Helper()
	for _, p := range keyProblems(t, schema, emitted) {
		t.Errorf("%s: %s", where, p)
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

// The check bites: a key missing from the schema, a required key not emitted and a closed schema are
// each reported, and a matching object is not.
func TestTheKeyCheckBites(t *testing.T) {
	schema := map[string]any{"required": []any{"a", "b"}, "properties": map[string]any{"a": map[string]any{}, "b": map[string]any{}}}
	if got := keyProblems(t, schema, map[string]any{"a": 1, "b": 2}); len(got) != 0 {
		t.Fatalf("a matching object is flagged: %v", got)
	}
	if got := keyProblems(t, schema, map[string]any{"a": 1, "b": 2, "person_id": 3}); len(got) != 1 || !strings.Contains(got[0], "person_id") {
		t.Fatalf("an undeclared key is not flagged: %v", got)
	}
	if got := keyProblems(t, schema, map[string]any{"a": 1}); len(got) != 1 || !strings.Contains(got[0], `"b" is required`) {
		t.Fatalf("a missing required key is not flagged: %v", got)
	}
	closed := map[string]any{"properties": map[string]any{}, "additionalProperties": false}
	if got := keyProblems(t, closed, map[string]any{}); len(got) != 1 {
		t.Fatalf("a closed schema is not flagged: %v", got)
	}
}

// Every message of the spec declares the Kafka headers, and the headers of an encoded message (with a
// trace in the context) satisfy that schema; the schema names exactly the headers the encoder can emit and
// pins the content type to the one the CloudEvents helper writes.
func TestTheMessagesDeclareTheKafkaHeadersTheEncoderWrites(t *testing.T) {
	spec := loadAsyncSpec(t)
	if len(spec.Components.Messages) != 5 {
		t.Fatalf("messages = %d", len(spec.Components.Messages))
	}
	for name, msg := range spec.Components.Messages {
		if msg.Headers["$ref"] != "#/components/schemas/EventHeaders" {
			t.Errorf("message %s declares headers %v, want a reference to EventHeaders", name, msg.Headers)
		}
	}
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
	if len(seen) != 9 {
		t.Fatalf("checked %d example ids, want 9", len(seen))
	}
}

// The qualification schemas are not vacuous either: a payload that loses a required field, is not of the right type or length, or carries the wrong type or schema is
// refused, and a grant without valid_until (a qualification that does not expire) is accepted.
func TestTheAsyncAPISchemasRefuseABrokenQualificationPayload(t *testing.T) {
	spec := loadAsyncSpec(t)
	evs := qualificationEvents(t)
	grant, err := events.Encoder{}.Encode(context.Background(), evs[0])
	check(t, err)
	open, err := events.Encoder{}.Encode(context.Background(), evs[1])
	check(t, err)
	revoke, err := events.Encoder{}.Encode(context.Background(), evs[3])
	check(t, err)
	mutate := func(m events.Message, f func(env, data map[string]any)) any {
		v := asJSONValue(t, m.Value).(map[string]any)
		f(v, v["data"].(map[string]any))
		return v
	}
	granted, revoked := validator(t, spec, "QualificationGrantedEvent"), validator(t, spec, "QualificationRevokedEvent")
	for name, v := range map[string]any{
		"no associate":       mutate(grant, func(_, d map[string]any) { delete(d, "associate_id") }),
		"no qualification":   mutate(grant, func(_, d map[string]any) { delete(d, "qualification") }),
		"no valid_from":      mutate(grant, func(_, d map[string]any) { delete(d, "valid_from") }),
		"no version":         mutate(grant, func(_, d map[string]any) { delete(d, "version") }),
		"no occurred_at":     mutate(grant, func(_, d map[string]any) { delete(d, "occurred_at") }),
		"version as text":    mutate(grant, func(_, d map[string]any) { d["version"] = "2" }),
		"version 1":          mutate(grant, func(_, d map[string]any) { d["version"] = 1 }),
		"a name of 65 bytes": mutate(grant, func(_, d map[string]any) { d["qualification"] = strings.Repeat("n", 65) }),
		"an empty name":      mutate(grant, func(_, d map[string]any) { d["qualification"] = "" }),
		"the revoke's type": mutate(grant, func(e, _ map[string]any) {
			e["type"] = "com.warehouse.wms.workforce-scheduling.associate.QualificationRevoked"
		}),
		"the shift entity": mutate(grant, func(e, _ map[string]any) {
			e["type"] = "com.warehouse.wms.workforce-scheduling.shift.QualificationGranted"
		}),
		"foreign schema": mutate(grant, func(e, _ map[string]any) {
			e["dataschema"] = "urn:warehouse:workforce-scheduling:events:QualificationGranted:v2"
		}),
		"no subject":         mutate(grant, func(e, _ map[string]any) { delete(e, "subject") }),
		"an associate of 65": mutate(grant, func(_, d map[string]any) { d["associate_id"] = strings.Repeat("a", 65) }),
	} {
		if err := granted(v); err == nil {
			t.Errorf("grant, %s: the schema accepted a broken payload", name)
		}
	}
	for name, v := range map[string]any{
		"no qualification": mutate(revoke, func(_, d map[string]any) { delete(d, "qualification") }),
		"no version":       mutate(revoke, func(_, d map[string]any) { delete(d, "version") }),
		"no occurred_at":   mutate(revoke, func(_, d map[string]any) { delete(d, "occurred_at") }),
		"the grant's type": mutate(revoke, func(e, _ map[string]any) {
			e["type"] = "com.warehouse.wms.workforce-scheduling.associate.QualificationGranted"
		}),
	} {
		if err := revoked(v); err == nil {
			t.Errorf("revoke, %s: the schema accepted a broken payload", name)
		}
	}
	if err := granted(asJSONValue(t, open.Value)); err != nil {
		t.Fatalf("a grant that does not expire is refused: %v", err)
	}
	for _, d := range []map[string]any{asJSONValue(t, grant.Value).(map[string]any)["data"].(map[string]any), asJSONValue(t, open.Value).(map[string]any)["data"].(map[string]any)} {
		if _, has := d["valid_until"]; has == (d["qualification"] == "Pick-Ünï") {
			t.Fatalf("valid_until must be present exactly for the qualification with a window: %v", d)
		}
	}
	if d := asJSONValue(t, revoke.Value).(map[string]any)["data"].(map[string]any); d["valid_from"] != nil || d["valid_until"] != nil {
		t.Fatalf("a revoke carries a window: %v", d)
	}
}

// The work rule schema is not vacuous either: a payload that loses a field, leaves a range, is not of the
// right type or carries the wrong type or schema is refused, and each bound of each range is accepted.
func TestTheAsyncAPISchemaRefusesABrokenWorkRulePayload(t *testing.T) {
	spec := loadAsyncSpec(t)
	m, err := events.Encoder{}.Encode(context.Background(), ruleEvents(t)[0])
	check(t, err)
	mutate := func(f func(env, data map[string]any)) any {
		v := asJSONValue(t, m.Value).(map[string]any)
		f(v, v["data"].(map[string]any))
		return v
	}
	valid := validator(t, spec, "WorkRulePolicyChangedEvent")
	if err := valid(asJSONValue(t, m.Value)); err != nil {
		t.Fatalf("the encoded event is refused: %v", err)
	}
	set := func(key string, v any) any { return mutate(func(_, d map[string]any) { d[key] = v }) }
	drop := func(key string) any { return mutate(func(_, d map[string]any) { delete(d, key) }) }
	broken := map[string]any{
		"no site": drop("site"), "no max_shift_minutes": drop("max_shift_minutes"), "no min_rest_minutes": drop("min_rest_minutes"),
		"no max_weekly_minutes": drop("max_weekly_minutes"), "no max_consecutive_days": drop("max_consecutive_days"),
		"no publish_notice_days": drop("publish_notice_days"), "no version": drop("version"), "no occurred_at": drop("occurred_at"),
		"shift 59": set("max_shift_minutes", 59), "shift 961": set("max_shift_minutes", 961), "rest -1": set("min_rest_minutes", -1),
		"rest 2881": set("min_rest_minutes", 2881), "weekly 59": set("max_weekly_minutes", 59), "weekly 10081": set("max_weekly_minutes", 10081),
		"days 0": set("max_consecutive_days", 0), "days 32": set("max_consecutive_days", 32), "notice -1": set("publish_notice_days", -1),
		"notice 61": set("publish_notice_days", 61), "version 0": set("version", 0), "version as text": set("version", "1"),
		"shift as text": set("max_shift_minutes", "480"), "an empty site": set("site", ""), "a site of 65": set("site", strings.Repeat("s", 65)),
		"the profile's type": mutate(func(e, _ map[string]any) {
			e["type"] = "com.warehouse.wms.workforce-scheduling.associate.WorkRulePolicyChanged"
		}),
		"foreign schema": mutate(func(e, _ map[string]any) {
			e["dataschema"] = "urn:warehouse:workforce-scheduling:events:WorkRulePolicyChanged:v2"
		}),
		"no subject": mutate(func(e, _ map[string]any) { delete(e, "subject") }),
	}
	for name, v := range broken {
		if err := valid(v); err == nil {
			t.Errorf("%s: the schema accepted a broken payload", name)
		}
	}
	for _, c := range []struct {
		key string
		v   int
	}{
		{"max_shift_minutes", 60}, {"max_shift_minutes", 960}, {"min_rest_minutes", 0}, {"min_rest_minutes", 2880},
		{"max_weekly_minutes", 60}, {"max_weekly_minutes", 10080}, {"max_consecutive_days", 1}, {"max_consecutive_days", 31},
		{"publish_notice_days", 0}, {"publish_notice_days", 60}, {"version", 1},
	} {
		if err := valid(set(c.key, c.v)); err != nil {
			t.Errorf("%s = %d is refused: %v", c.key, c.v, err)
		}
	}
}

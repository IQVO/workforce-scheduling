package events_test

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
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
// and a cancel.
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
	return append(out, oneOff.PullEvents()...)
}

// Every event the domain can raise, encoded, is a valid message of the spec: the envelope and `data`
// satisfy the schema the spec publishes for its type.
func TestEncodedEventsSatisfyTheAsyncAPISchemas(t *testing.T) {
	spec := loadAsyncSpec(t)
	evs := everyKindOfEvent(t)
	if len(evs) != 4 {
		t.Fatalf("fixtures raised %d events, want a schedule, a reschedule, a cancel and a one-off schedule", len(evs))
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
	for _, name := range events.EncodedEventNames() {
		env, ok := spec.Components.Schemas[name+"Event"].(map[string]any)
		if !ok {
			t.Fatalf("no schema %sEvent", name)
		}
		props := env["properties"].(map[string]any)
		for attr, want := range map[string]string{
			"type": cloudevents.Type(events.EntityShift, name), "source": cloudevents.Source,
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

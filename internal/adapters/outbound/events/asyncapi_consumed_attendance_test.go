package events_test

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// pinnedAttendancePath is the byte copy of workforce-management's own AsyncAPI that the attendance consumer is tested
// against; the pinned-contracts job holds it equal to the producer's develop.
const pinnedAttendancePath = "../../inbound/kafka/testdata/workforce-management.asyncapi.yaml"

// attendanceProducerMessage maps each consumed attendance message to the message of the producer's contract that
// describes the same occurrence on the integration topic (the producer also has an analytics form of the same type).
var attendanceProducerMessage = map[string]string{
	"AssociateShiftStarted": "AssociateShiftStartedIntegration",
	"AssociateShiftEnded":   "AssociateShiftEndedIntegration",
}

type workforceSpec struct {
	Channels map[string]struct {
		Subscribe *struct {
			Message struct {
				OneOf []struct {
					Ref string `yaml:"$ref"`
				} `yaml:"oneOf"`
			} `yaml:"message"`
		} `yaml:"subscribe"`
	} `yaml:"channels"`
	Components struct {
		Messages map[string]struct {
			Examples []struct {
				Name    string         `yaml:"name"`
				Payload map[string]any `yaml:"payload"`
			} `yaml:"examples"`
		} `yaml:"messages"`
		Schemas map[string]any `yaml:"schemas"`
	} `yaml:"components"`
}

func loadWorkforceSpec(t *testing.T) workforceSpec {
	t.Helper()
	raw, err := os.ReadFile(pinnedAttendancePath)
	check(t, err)
	var s workforceSpec
	check(t, yaml.Unmarshal(raw, &s))
	return s
}

// eventPart is the second member of the allOf of the producer's event schema: its own type, dataschema and data.
func (w workforceSpec) eventPart(message string) map[string]any {
	schema, _ := w.Components.Schemas[message+"Event"].(map[string]any)
	all, _ := schema["allOf"].([]any)
	if len(all) != 2 {
		return nil
	}
	part, _ := all[1].(map[string]any)
	return part
}

func (w workforceSpec) dataSchema(message string) map[string]any {
	props, _ := w.eventPart(message)["properties"].(map[string]any)
	data, _ := props["data"].(map[string]any)
	return data
}

func (w workforceSpec) topicOf(message string) string {
	for topic, ch := range w.Channels {
		if ch.Subscribe == nil {
			continue
		}
		for _, ref := range ch.Subscribe.Message.OneOf {
			if strings.HasSuffix(ref.Ref, "/"+message) {
				return topic
			}
		}
	}
	return ""
}

// attendanceProblems holds the consumed attendance messages to the pinned contract of workforce-management: the topic,
// the type, the dataschema and the source, the fields read and which are required, and every example of the producer.
func attendanceProblems(t *testing.T, spec asyncSpec, producer workforceSpec) []string {
	t.Helper()
	var out []string
	for ours, theirs := range attendanceProducerMessage {
		out = append(out, attendanceMessageProblems(t, spec, producer, ours, theirs)...)
	}
	slices.Sort(out)
	return out
}

func attendanceMessageProblems(t *testing.T, spec asyncSpec, producer workforceSpec, ours, theirs string) []string {
	t.Helper()
	var out []string
	bad := func(format string, args ...any) { out = append(out, ours+": "+fmt.Sprintf(format, args...)) }
	examples := producer.Components.Messages[theirs].Examples
	if len(examples) == 0 {
		return []string{ours + ": the producer's contract has no examples of " + theirs}
	}
	topic := producer.topicOf(theirs)
	onChannel := false
	for _, ch := range spec.Channels {
		if _, ok := ch.Messages[ours]; ok {
			onChannel = true
			if ch.Address != topic {
				bad("sits on the channel %q, the producer documents it on %q", ch.Address, topic)
			}
		}
	}
	if !onChannel {
		bad("is on no channel")
	}
	if !hasConsumedOperation(spec, ours) {
		bad("no `receive` operation tagged consumed names it")
	}
	env := schemaOf(t, spec, ours+"Event")
	part := producer.eventPart(theirs)
	props, _ := part["properties"].(map[string]any)
	for _, attr := range []string{"type", "dataschema"} {
		if want := constOf(part, attr); constOf(env, attr) != want {
			bad("%s is %v, the producer promises %v", attr, constOf(env, attr), want)
		}
	}
	if props == nil {
		bad("the producer's event schema has no properties of its own")
	}
	if want := examples[0].Payload["source"]; constOf(env, "source") != want {
		bad("source is %v, the producer's examples carry %v", constOf(env, "source"), want)
	}
	out = append(out, attendanceDataProblems(t, spec, producer, ours, theirs)...)
	valid := validator(t, spec, ours+"Event")
	for _, ex := range examples {
		raw, err := json.Marshal(ex.Payload)
		check(t, err)
		var v any
		check(t, json.Unmarshal(raw, &v))
		if err := valid(v); err != nil {
			bad("the producer's example %q does not satisfy the consumed schema: %v", ex.Name, err)
		}
	}
	return out
}

func attendanceDataProblems(t *testing.T, spec asyncSpec, producer workforceSpec, ours, theirs string) []string {
	t.Helper()
	var out []string
	bad := func(format string, args ...any) { out = append(out, ours+" data: "+fmt.Sprintf(format, args...)) }
	mine := schemaOf(t, spec, ours+"Data")
	other := producer.dataSchema(theirs)
	if other == nil {
		return []string{ours + ": the producer's contract has no data schema for " + theirs}
	}
	theirProps, _ := other["properties"].(map[string]any)
	myProps, _ := mine["properties"].(map[string]any)
	for field, def := range myProps {
		o, ok := theirProps[field].(map[string]any)
		if !ok {
			bad("reads %q, which the producer does not declare", field)
			continue
		}
		if def.(map[string]any)["type"] != o["type"] {
			bad("%q is %v here and %v at the producer", field, def.(map[string]any)["type"], o["type"])
		}
	}
	mineReq, theirReq := requiredOf(mine), anyStrings(other["required"])
	for _, f := range mineReq {
		if !slices.Contains(theirReq, f) {
			bad("requires %q, which the producer may omit", f)
		}
	}
	for _, f := range theirReq {
		if !slices.Contains(mineReq, f) {
			bad("does not require %q, which the producer always sends", f)
		}
	}
	return out
}

func anyStrings(v any) []string {
	var out []string
	list, _ := v.([]any)
	for _, x := range list {
		out = append(out, x.(string))
	}
	slices.Sort(out)
	return out
}

// The consumed attendance declaration says what workforce-management's pinned contract says.
func TestEveryConsumedAttendanceMessageIsThePinnedProducers(t *testing.T) {
	if got := attendanceProblems(t, loadAsyncSpec(t), loadWorkforceSpec(t)); len(got) != 0 {
		t.Fatalf("the consumed declaration differs from the pinned producer's contract:\n  %s", strings.Join(got, "\n  "))
	}
}

// The sensor is not vacuous: each way the declaration can drift from the producer is reported.
func TestTheAttendanceSensorBites(t *testing.T) {
	producer := loadWorkforceSpec(t)
	schemaProps := func(s *asyncSpec, schema string) map[string]any {
		return s.Components.Schemas[schema].(map[string]any)["properties"].(map[string]any)
	}
	for name, f := range map[string]func(s *asyncSpec){
		"another type": func(s *asyncSpec) {
			schemaProps(s, "AssociateShiftStartedEvent")["type"].(map[string]any)["const"] = "com.warehouse.wes.workforce-management.associate.Other"
		},
		"another dataschema": func(s *asyncSpec) {
			schemaProps(s, "AssociateShiftEndedEvent")["dataschema"].(map[string]any)["const"] = "urn:warehouse:workforce-management:events:AssociateShiftEnded:v2"
		},
		"another source": func(s *asyncSpec) {
			schemaProps(s, "AssociateShiftStartedEvent")["source"].(map[string]any)["const"] = "/warehouse/elsewhere"
		},
		"another topic": func(s *asyncSpec) {
			ch := s.Channels["workforceEvents"]
			ch.Address = "warehouse.workforce.other"
			s.Channels["workforceEvents"] = ch
		},
		"a field the producer does not have": func(s *asyncSpec) {
			schemaProps(s, "AssociateShiftStartedData")["colour"] = map[string]any{"type": "string"}
		},
		"a field of another type": func(s *asyncSpec) {
			schemaProps(s, "AssociateShiftEndedData")["site_code"].(map[string]any)["type"] = "integer"
		},
		"a field required that the producer may omit": func(s *asyncSpec) {
			d := s.Components.Schemas["AssociateShiftStartedData"].(map[string]any)
			d["required"] = append(d["required"].([]any), "site_code")
		},
		"a field the producer always sends, not required": func(s *asyncSpec) {
			d := s.Components.Schemas["AssociateShiftEndedData"].(map[string]any)
			d["required"] = []any{}
		},
		"a schema that refuses the producer's examples": func(s *asyncSpec) {
			schemaProps(s, "AssociateShiftStartedEvent")["time"].(map[string]any)["const"] = "never"
		},
		"no receive operation": func(s *asyncSpec) { delete(s.Operations, "receiveAttendance") },
	} {
		spec := loadAsyncSpec(t)
		f(&spec)
		if len(attendanceProblems(t, spec, producer)) == 0 {
			t.Errorf("%s: the sensor did not notice", name)
		}
	}
}

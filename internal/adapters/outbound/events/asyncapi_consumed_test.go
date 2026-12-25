package events_test

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// pinnedProducerPath is the byte copy of warehouse-planning's own AsyncAPI that the consumer is tested against; the
// pinned-contracts job holds it equal to the producer's develop.
const pinnedProducerPath = "../../inbound/kafka/testdata/warehouse-planning.asyncapi.yaml"

// producerSpec is the slice of the producer's AsyncAPI the consumed declaration is held to: where each message sits,
// its examples and the schema of its data.
type producerSpec struct {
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

func loadProducerSpec(t *testing.T) producerSpec {
	t.Helper()
	raw, err := os.ReadFile(pinnedProducerPath)
	check(t, err)
	var s producerSpec
	check(t, yaml.Unmarshal(raw, &s))
	return s
}

// topicOf is the topic the producer's own spec documents a message on (its channel key).
func (p producerSpec) topicOf(message string) string {
	for topic, ch := range p.Channels {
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

func constOf(schema any, prop string) any {
	props, _ := schema.(map[string]any)["properties"].(map[string]any)
	p, _ := props[prop].(map[string]any)
	return p["const"]
}

// consumedProblems compares every message of the spec tagged `consumed` with the producer's own contract and returns
// what differs: the topic it sits on, the type and dataschema it promises, the data fields it reads (each must exist in
// the producer's data schema, with the same type and enum), the fields it requires (each must be required by the
// producer: a field the producer may omit is optional here) and the producer's own examples (each must satisfy the
// consumed schema). An empty result is a declaration that says what the producer says.
func consumedProblems(t *testing.T, spec asyncSpec, producer producerSpec) []string {
	t.Helper()
	var out []string
	names := consumedMessages(spec)
	if len(names) == 0 {
		return []string{"no message is tagged consumed: the consumed contract is not declared"}
	}
	planned := 0
	for _, name := range names {
		if _, ownPin := attendanceProducerMessage[name]; ownPin {
			continue // held to workforce-management's pinned contract by attendanceProblems
		}
		planned++
		out = append(out, consumedMessageProblems(t, spec, producer, name)...)
	}
	if planned == 0 {
		return []string{"no message of warehouse-planning is tagged consumed: the consumed contract is not declared"}
	}
	return out
}

func consumedMessageProblems(t *testing.T, spec asyncSpec, producer producerSpec, name string) []string {
	t.Helper()
	var out []string
	bad := func(format string, args ...any) { out = append(out, name+": "+fmt.Sprintf(format, args...)) }
	examples := producer.Components.Messages[name].Examples
	if len(examples) == 0 {
		bad("the producer's contract has no examples of it")
		return out
	}
	// the channel: its address is the topic the producer documents the message on, and nothing else is on it as an own message
	topic := producer.topicOf(name)
	onChannel := false
	for _, ch := range spec.Channels {
		if _, ok := ch.Messages[name]; ok {
			onChannel = true
			if ch.Address != topic {
				bad("sits on the channel %q, the producer documents it on %q", ch.Address, topic)
			}
		}
	}
	if !onChannel {
		bad("is on no channel")
	}
	if !hasConsumedOperation(spec, name) {
		bad("no `receive` operation tagged consumed names it")
	}
	// the envelope constants
	env := schemaOf(t, spec, name+"Event")
	for _, attr := range []string{"type", "dataschema", "source", "specversion"} {
		want := examples[0].Payload[attr]
		if got := constOf(env, attr); got != want {
			bad("%s is %v, the producer's examples carry %v", attr, got, want)
		}
	}
	out = append(out, dataProblems(t, spec, producer, name)...)
	valid := validator(t, spec, name+"Event")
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

// hasConsumedOperation is true when a `receive` operation tagged consumed names the channel that carries the message.
func hasConsumedOperation(spec asyncSpec, name string) bool {
	for _, op := range spec.Operations {
		consumed := false
		for _, tag := range op.Tags {
			consumed = consumed || tag.Name == "consumed"
		}
		if op.Action != "receive" || !consumed {
			continue
		}
		for id, ch := range spec.Channels {
			if _, ok := ch.Messages[name]; ok && op.Channel["$ref"] == "#/channels/"+id {
				return true
			}
		}
	}
	return false
}

// dataProblems holds the fields of the consumed data to the producer's schema of the same name.
func dataProblems(t *testing.T, spec asyncSpec, producer producerSpec, name string) []string {
	t.Helper()
	var out []string
	bad := func(format string, args ...any) { out = append(out, name+" data: "+fmt.Sprintf(format, args...)) }
	ours := schemaOf(t, spec, name+"Data")
	theirs, ok := producer.Components.Schemas[name+"Data"].(map[string]any)
	if !ok {
		return []string{name + ": the producer's contract has no " + name + "Data schema"}
	}
	theirProps, _ := theirs["properties"].(map[string]any)
	ourProps, _ := ours["properties"].(map[string]any)
	for field, def := range ourProps {
		other, ok := theirProps[field].(map[string]any)
		if !ok {
			bad("reads %q, which the producer does not declare", field)
			continue
		}
		mine := def.(map[string]any)
		if mine["type"] != other["type"] {
			bad("%q is %v here and %v at the producer", field, mine["type"], other["type"])
		}
		if !reflect.DeepEqual(mine["enum"], other["enum"]) {
			bad("%q has the values %v here and %v at the producer", field, mine["enum"], other["enum"])
		}
	}
	mineRequired, theirRequired := requiredOf(ours), requiredOf(theirs)
	for _, field := range mineRequired {
		if !slices.Contains(theirRequired, field) {
			bad("requires %q, which the producer may omit", field)
		}
	}
	for _, field := range theirRequired {
		if !slices.Contains(mineRequired, field) {
			bad("does not require %q, which the producer always sends and the consumer reads", field)
		}
	}
	return out
}

func requiredOf(schema map[string]any) []string {
	var out []string
	for _, v := range schema["required"].([]any) {
		out = append(out, v.(string))
	}
	sort.Strings(out)
	return out
}

// The consumed declaration says what the producer's own pinned contract says: where the message sits, its type and
// dataschema, the fields it reads, which of them are required, and every example the producer publishes is accepted.
func TestEveryConsumedMessageIsThePinnedProducers(t *testing.T) {
	if got := consumedProblems(t, loadAsyncSpec(t), loadProducerSpec(t)); len(got) != 0 {
		t.Fatalf("the consumed declaration differs from the pinned producer's contract:\n  %s", strings.Join(got, "\n  "))
	}
}

// The sensor is not vacuous: each way the declaration can drift from the producer is reported.
func TestTheConsumedSensorBites(t *testing.T) {
	producer := loadProducerSpec(t)
	mutate := func(f func(s *asyncSpec)) []string {
		spec := loadAsyncSpec(t)
		f(&spec)
		return consumedProblems(t, spec, producer)
	}
	schemaProps := func(s *asyncSpec, schema string) map[string]any {
		return s.Components.Schemas[schema].(map[string]any)["properties"].(map[string]any)
	}
	for name, f := range map[string]func(s *asyncSpec){
		"another type": func(s *asyncSpec) {
			schemaProps(s, "LabourPlanCommittedEvent")["type"].(map[string]any)["const"] = "com.warehouse.wes.warehouse-planning.labourplan.Other"
		},
		"another dataschema": func(s *asyncSpec) {
			schemaProps(s, "LabourPlanCommittedEvent")["dataschema"].(map[string]any)["const"] = "urn:warehouse:warehouse-planning:events:LabourPlanCommitted:v2"
		},
		"another source": func(s *asyncSpec) {
			schemaProps(s, "LabourPlanCommittedEvent")["source"].(map[string]any)["const"] = "/warehouse/elsewhere"
		},
		"another topic": func(s *asyncSpec) {
			ch := s.Channels["warehousePlanningEvents"]
			ch.Address = "warehouse.warehouse-planning.other"
			s.Channels["warehousePlanningEvents"] = ch
		},
		"a field the producer does not have": func(s *asyncSpec) {
			schemaProps(s, "LabourPlanCommittedData")["colour"] = map[string]any{"type": "string"}
		},
		"a field of another type": func(s *asyncSpec) {
			schemaProps(s, "LabourPlanCommittedData")["planned_heads"].(map[string]any)["type"] = "string"
		},
		"another enum": func(s *asyncSpec) {
			schemaProps(s, "LabourPlanCommittedData")["heads_source"].(map[string]any)["enum"] = []any{"request"}
		},
		"a field required that the producer may omit": func(s *asyncSpec) {
			d := s.Components.Schemas["LabourPlanCommittedData"].(map[string]any)
			d["required"] = append(d["required"].([]any), "scheduled_shift_id")
		},
		"a field the producer always sends, not required": func(s *asyncSpec) {
			d := s.Components.Schemas["LabourPlanCommittedData"].(map[string]any)
			d["required"] = d["required"].([]any)[1:]
		},
		"a schema that refuses the producer's examples": func(s *asyncSpec) {
			schemaProps(s, "LabourPlanCommittedData")["hours"].(map[string]any)["maximum"] = 1
		},
		"no receive operation": func(s *asyncSpec) { delete(s.Operations, "receiveLabourPlanCommitted") },
		"no consumed tag": func(s *asyncSpec) {
			m := s.Components.Messages["LabourPlanCommitted"]
			m.Tags = nil
			s.Components.Messages["LabourPlanCommitted"] = m
		},
	} {
		if len(mutate(f)) == 0 {
			t.Errorf("%s: the sensor did not notice", name)
		}
	}
}

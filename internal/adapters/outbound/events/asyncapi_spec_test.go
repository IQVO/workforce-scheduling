package events_test

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"gopkg.in/yaml.v3"
)

// asyncSpec is the slice of apis/asyncapi.yaml these tests read: the channel, its messages and the
// schemas, kept as plain maps so they can be handed to a JSON Schema validator.
type asyncSpec struct {
	Channels map[string]struct {
		Address  string                       `yaml:"address"`
		Messages map[string]map[string]string `yaml:"messages"`
	} `yaml:"channels"`
	Operations map[string]struct {
		Action string `yaml:"action"`
		Tags   []struct {
			Name string `yaml:"name"`
		} `yaml:"tags"`
		Channel map[string]string `yaml:"channel"`
	} `yaml:"operations"`
	Components struct {
		Messages map[string]struct {
			Tags []struct {
				Name string `yaml:"name"`
			} `yaml:"tags"`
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

// consumedMessage tells a message another context owns (tag `consumed`, the spec-breaking kit's own marker) from one
// this service raises.
func consumedMessage(spec asyncSpec, name string) bool {
	for _, tag := range spec.Components.Messages[name].Tags {
		if tag.Name == "consumed" {
			return true
		}
	}
	return false
}

// specMessages is the names of the messages this service RAISES, in the order of the domain's event names: the ones not
// tagged `consumed`.
func specMessages(spec asyncSpec) []string {
	var names []string
	for name := range spec.Components.Messages {
		if !consumedMessage(spec, name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// consumedMessages is the names of the messages tagged `consumed`.
func consumedMessages(spec asyncSpec) []string {
	var names []string
	for name := range spec.Components.Messages {
		if consumedMessage(spec, name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// ownChannels is the channels that carry at least one message this service raises: a channel whose messages are all
// consumed documents another context's topic.
func ownChannels(spec asyncSpec) []string {
	var out []string
	for id, ch := range spec.Channels {
		for name := range ch.Messages {
			if !consumedMessage(spec, name) {
				out = append(out, id)
				break
			}
		}
	}
	sort.Strings(out)
	return out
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

package kafka

// Consumer contract tests (E1-E4) for the warehouse-planning edge. LabourPlanConsumer reads LabourPlanTopic
// (warehouse.warehouse-planning.events) and acts on the full CloudEvents type of LabourPlanCommitted only. The
// contract is the PINNED copy of warehouse-planning's own apis/asyncapi.yaml (testdata/warehouse-planning.asyncapi.yaml,
// registered in contracts/pinned.json; the pinned-contracts CI job fails when the copy drifts from
// IQVO/warehouse-planning@develop). That file documents the producer's own topics under `subscribe:` (channel
// perspective), keyed by the topic name.
// Last refreshed to the develop that adds the shift projection events (PathProjectionUpdated, CutoffAtRisk,
// CutoffRiskCleared; the producer's ADR 0031) to the topic: additive, LabourPlanCommitted is unchanged, and the new messages
// are named as ignored in labour_plan_ignored_test.go.
//
// The golden fixtures are the producer spec's OWN examples, read from the pin: nothing here is hand-written JSON.

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// E1: the topic the reader subscribes to is a topic the producer produces, and it documents both types this
// consumer must tell apart.
func TestPinnedAsyncAPICoversTheSubscription(t *testing.T) {
	spec := loadPinned(t)
	ch, ok := spec.Channels[LabourPlanTopic]
	if !ok || ch.Subscribe == nil {
		t.Fatalf("the reader subscribes to %q but the producer's pinned spec does not produce it (its own topics live under `subscribe:`)", LabourPlanTopic)
	}
	var documented []string
	for _, ref := range ch.Subscribe.Message.OneOf {
		documented = append(documented, ref.Ref[strings.LastIndex(ref.Ref, "/")+1:])
	}
	for _, want := range []string{"LabourPlanCommitted", "LabourPlanDriftDetected"} {
		if !contains(documented, want) {
			t.Errorf("the pinned topic does not document %s: %v", want, documented)
		}
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// E1 (constants): the type and the dataschema this consumer dispatches on are the ones the producer's examples carry.
func TestTheConstantsAreTheProducers(t *testing.T) {
	for _, ex := range loadPinned(t).Components.Messages["LabourPlanCommitted"].Examples {
		if ex.Payload["type"] != typeLabourPlanCommitted || ex.Payload["dataschema"] != dataSchemaLabourPlanCommitted {
			t.Errorf("example %s: type %v dataschema %v, the consumer reads %q and %q", ex.Name, ex.Payload["type"], ex.Payload["dataschema"], typeLabourPlanCommitted, dataSchemaLabourPlanCommitted)
		}
	}
}

// E2: every example of LabourPlanCommitted decodes through the REAL decode path and is applied; the drift event is
// documented on the same topic and is ignored.
func TestGoldenEventsDecode(t *testing.T) {
	spec := loadPinned(t)
	for _, ex := range spec.Components.Messages["LabourPlanCommitted"].Examples {
		t.Run(ex.Name, func(t *testing.T) {
			m, err := decodeLabourPlan(messageOf(t, example(t, "LabourPlanCommitted", ex.Name)).Value, []byte(ex.Payload["subject"].(string)))
			if err != nil || !m.relevant || m.id != ex.Payload["id"] {
				t.Fatalf("decode = %+v, %v", m, err)
			}
			h := newHarness(t)
			h.mustRun(t, messageOf(t, example(t, "LabourPlanCommitted", ex.Name)))
			if len(h.dlq.written) != 0 || len(h.observer.outcomes) != 1 {
				t.Fatalf("outcomes %v, dead letters %d", h.observer.outcomes, len(h.dlq.written))
			}
		})
	}
	for _, ex := range spec.Components.Messages["LabourPlanDriftDetected"].Examples {
		h := newHarness(t)
		h.mustRun(t, messageOf(t, example(t, "LabourPlanDriftDetected", ex.Name)))
		if len(h.dlq.written) != 0 || len(h.reader.committed) != 1 || h.observer.count(usecases.OutcomeUnknown) != 1 || len(h.store.EventNames()) != 0 {
			t.Fatalf("the drift event %s: dead letters %d, outcomes %v", ex.Name, len(h.dlq.written), h.observer.outcomes)
		}
	}
}

// E2: the optional fields of the producer's examples: shift_start omitted (not null), scheduled_shift_id omitted.
func TestTheOptionalFieldsAreOptional(t *testing.T) {
	without := example(t, "LabourPlanCommitted", "requestedWithoutShiftStart")
	if _, has := without["data"].(map[string]any)["shift_start"]; has {
		t.Fatal("the producer's example is expected to omit shift_start")
	}
	m, err := decodeLabourPlan(messageOf(t, without).Value, []byte(without["subject"].(string)))
	if err != nil || !m.req.ShiftStart.IsZero() || m.req.Matched() {
		t.Fatalf("a plan without a shift start and without a scheduled shift: %+v, %v", m.req, err)
	}
	named := example(t, "LabourPlanCommitted", "namesAScheduledShift")
	m, err = decodeLabourPlan(messageOf(t, named).Value, []byte(named["subject"].(string)))
	if err != nil || !m.req.Matched() || m.req.ShiftStart.IsZero() || m.req.ScheduledShift != namedShift {
		t.Fatalf("a plan that names its shift: %+v, %v", m.req, err)
	}
}

// E3: the producer's examples carry the mandatory CloudEvents envelope invariants.
func TestCloudEventsEnvelopeInvariants(t *testing.T) {
	spec := loadPinned(t)
	for _, name := range []string{"LabourPlanCommitted", "LabourPlanDriftDetected"} {
		for _, ex := range spec.Components.Messages[name].Examples {
			for _, attr := range []string{"specversion", "id", "source", "type", "subject", "time", "datacontenttype", "dataschema"} {
				if s, _ := ex.Payload[attr].(string); s == "" {
					t.Errorf("%s/%s: mandatory attribute %q is empty", name, ex.Name, attr)
				}
			}
			if !strings.HasPrefix(ex.Payload["dataschema"].(string), "urn:warehouse:warehouse-planning:") {
				t.Errorf("%s/%s: dataschema %v does not name the producer", name, ex.Name, ex.Payload["dataschema"])
			}
		}
	}
}

// E4: extra data keys do not break the decoder; an unknown dataschema version is dead-lettered, never applied.
func TestUnknownAttributesTolerated(t *testing.T) {
	t.Run("extra data keys are ignored", func(t *testing.T) {
		e := withData(example(t, "LabourPlanCommitted", "namesAScheduledShift"), map[string]any{"aFieldThisVersionDoesNotKnow": "forward compatibility"})
		h := newHarness(t)
		h.mustRun(t, messageOf(t, e))
		if len(h.dlq.written) != 0 || h.observer.count(usecases.OutcomeApplied) != 1 {
			t.Fatalf("outcomes %v, dead letters %d", h.observer.outcomes, len(h.dlq.written))
		}
	})
	t.Run("unknown dataschema version follows the dead-letter policy", func(t *testing.T) {
		e := example(t, "LabourPlanCommitted", "namesAScheduledShift")
		e["dataschema"] = strings.Replace(e["dataschema"].(string), ":v1", ":v999", 1)
		raw, _ := json.Marshal(e)
		h := newHarness(t)
		h.mustRun(t, messageOf(t, e))
		if len(h.dlq.written) != 1 || string(h.dlq.written[0].Value) != string(raw) || len(h.store.EventNames()) != 0 {
			t.Fatalf("a payload of an unknown version must be dead-lettered whole and never applied: %d dead letters", len(h.dlq.written))
		}
	})
}

// The declaration of the consumed message in this service's own AsyncAPI (apis/asyncapi.yaml, tag `consumed`) names the
// topic, the type and the dataschema the consumer dispatches on: the spec and the code cannot say two things.
func TestTheConsumedDeclarationNamesWhatTheConsumerDispatchesOn(t *testing.T) {
	raw, err := os.ReadFile("../../../../apis/asyncapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Channels map[string]struct {
			Address  string                       `yaml:"address"`
			Messages map[string]map[string]string `yaml:"messages"`
		} `yaml:"channels"`
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					Const string `yaml:"const"`
				} `yaml:"properties"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	topics := 0
	for _, ch := range spec.Channels {
		if _, ok := ch.Messages["LabourPlanCommitted"]; ok {
			topics++
			if ch.Address != LabourPlanTopic {
				t.Errorf("the consumed message is declared on %q, the consumer reads %q", ch.Address, LabourPlanTopic)
			}
		}
	}
	env := spec.Components.Schemas["LabourPlanCommittedEvent"].Properties
	if topics != 1 || env["type"].Const != typeLabourPlanCommitted || env["dataschema"].Const != dataSchemaLabourPlanCommitted {
		t.Fatalf("declared on %d channels with type %q and dataschema %q, the consumer dispatches on %q and %q", topics, env["type"].Const, env["dataschema"].Const, typeLabourPlanCommitted, dataSchemaLabourPlanCommitted)
	}
}

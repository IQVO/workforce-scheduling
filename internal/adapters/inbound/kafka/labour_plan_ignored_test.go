package kafka

import (
	"sort"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// labourPlanIgnored names every message of warehouse-planning's topic this consumer does NOT act on: it reads
// LabourPlanCommitted and nothing else. A message the producer adds to that channel fails
// TestEveryOtherMessageOfThePlanningTopicIsNamedAsIgnored until it is read or named here: ignoring one is a decision.
var labourPlanIgnored = map[string]string{
	"CapacityPlanCreated":       "capacity plans are not an input of the coverage",
	"CapacityPlanPublished":     "capacity plans are not an input of the coverage",
	"CapacityShortageDetected":  "capacity plans are not an input of the coverage",
	"BottleneckDetected":        "capacity plans are not an input of the coverage",
	"CapacityPlanSuperseded":    "capacity plans are not an input of the coverage",
	"ProcessCapacityRegistered": "process capacity is not an input of the coverage",
	"ProcessCapacityChanged":    "process capacity is not an input of the coverage",
	"WorkloadForecastReceived":  "the forecast is not an input of the coverage",
	"LabourPlanDriftDetected":   "the coverage derives its own gap from the committed plan (ADR 0014)",
	"PathProjectionUpdated":     "shift projection per path (producer ADR 0031): workforce-management's concern, counts only",
	"CutoffAtRisk":              "shift projection alert (producer ADR 0031): workforce-management's concern",
	"CutoffRiskCleared":         "shift projection alert (producer ADR 0031): workforce-management's concern",
}

func planningTopicMessages(t *testing.T) map[string]bool {
	t.Helper()
	ch := loadPinned(t).Channels[LabourPlanTopic]
	if ch.Subscribe == nil {
		t.Fatalf("the pinned spec does not produce %q", LabourPlanTopic)
	}
	on := map[string]bool{}
	for _, ref := range ch.Subscribe.Message.OneOf {
		on[ref.Ref[strings.LastIndex(ref.Ref, "/")+1:]] = true
	}
	return on
}

// The pinned topic documents the one message this consumer reads, the ignored ones and nothing else.
func TestEveryOtherMessageOfThePlanningTopicIsNamedAsIgnored(t *testing.T) {
	on := planningTopicMessages(t)
	var unnamed []string
	for name := range on {
		if _, named := labourPlanIgnored[name]; !named && name != "LabourPlanCommitted" {
			unnamed = append(unnamed, name)
		}
	}
	sort.Strings(unnamed)
	if len(unnamed) > 0 {
		t.Errorf("the pinned topic carries messages this consumer neither reads nor names as ignored: %v", unnamed)
	}
	for name, why := range labourPlanIgnored {
		if !on[name] {
			t.Errorf("%s is named as ignored (%s) but is no longer on the pinned topic: drop it", name, why)
		}
	}
}

// Every example of every ignored message, as the producer wrote it, goes through the real decoder and consumer: its offset is
// committed past, nothing is stored, nothing is dead-lettered, and the only thing seen is the one "unknown" outcome.
func TestEveryExampleOfAnIgnoredPlanningMessageIsCommittedPastAndNothingElse(t *testing.T) {
	pin := loadPinned(t)
	for name := range labourPlanIgnored {
		exs := pin.Components.Messages[name].Examples
		if len(exs) == 0 {
			t.Fatalf("%s has no example in the pin: an ignored message must be run through the consumer", name)
		}
		for _, ex := range exs {
			t.Run(name+"/"+ex.Name, func(t *testing.T) {
				h := newHarness(t)
				h.mustRun(t, messageOf(t, example(t, name, ex.Name)))
				if len(h.reader.committed) != 1 {
					t.Fatalf("the message must be committed past: %d commits", len(h.reader.committed))
				}
				if len(h.dlq.written) != 0 || len(h.store.EventNames()) != 0 || len(h.store.Messages()) != 0 || len(h.store.Appended()) != 0 {
					t.Fatalf("dead letters %d, events %v: want nothing stored and nothing dead-lettered", len(h.dlq.written), h.store.EventNames())
				}
				if len(h.observer.outcomes) != 1 || h.observer.outcomes[0] != usecases.OutcomeUnknown || h.observer.applied != 0 {
					t.Fatalf("outcomes %v, applied stamps %d: want one %q and no applied stamp", h.observer.outcomes, h.observer.applied, usecases.OutcomeUnknown)
				}
			})
		}
	}
}

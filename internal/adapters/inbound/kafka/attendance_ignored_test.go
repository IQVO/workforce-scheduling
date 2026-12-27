package kafka

import (
	"sort"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// attendanceIgnored names every message of the producer's integration topic the attendance consumer does NOT read, and why.
// A message the producer adds to that channel fails TestEveryOtherMessageOfThePinnedTopicIsNamedAsIgnored until it is read
// or named here: ignoring one is a decision, not an accident of the dispatch.
var attendanceIgnored = map[string]string{
	pinnedShiftPlan:         "a committed plan: the labour-plan consumer reads it from this same topic, not this one",
	"PathHeadcountSampled":  "head counts per site and path (producer ADR 0049): planning's shift projection reads them; attendance is per associate",
	"LabourMoveRecommended": "a recommended move of heads between two paths (producer ADR 0049): a supervisor reads it over REST; attendance is per associate",
}

// The pinned topic documents the two attendance messages, the ignored ones and nothing else.
func TestEveryOtherMessageOfThePinnedTopicIsNamedAsIgnored(t *testing.T) {
	ch := loadAttendancePin(t).Channels[AttendanceTopic]
	if ch.Subscribe == nil {
		t.Fatalf("the pinned spec does not produce %q", AttendanceTopic)
	}
	onTopic := map[string]bool{}
	for _, ref := range ch.Subscribe.Message.OneOf {
		onTopic[ref.Ref[strings.LastIndex(ref.Ref, "/")+1:]] = true
	}
	var unnamed []string
	for name := range onTopic {
		if name == pinnedStarted || name == pinnedEnded {
			continue
		}
		if _, named := attendanceIgnored[name]; !named {
			unnamed = append(unnamed, name)
		}
	}
	sort.Strings(unnamed)
	if len(unnamed) > 0 {
		t.Errorf("the pinned topic carries messages this consumer neither reads nor names as ignored: %v", unnamed)
	}
	for name, why := range attendanceIgnored {
		if !onTopic[name] {
			t.Errorf("%s is named as ignored (%s) but is no longer on the pinned topic: drop it", name, why)
		}
	}
}

// Every example of every ignored message, as the producer wrote it, goes through the real decoder and consumer: its offset
// is committed past, nothing is stored, nothing is dead-lettered, and the only thing seen is the one "unknown" outcome.
func TestEveryExampleOfAnIgnoredMessageIsCommittedPastAndNothingElse(t *testing.T) {
	pin := loadAttendancePin(t)
	for name := range attendanceIgnored {
		exs := pin.Components.Messages[name].Examples
		if len(exs) == 0 {
			t.Fatalf("%s has no example in the pin: an ignored message must be run through the consumer", name)
		}
		for _, ex := range exs {
			t.Run(name+"/"+ex.Name, func(t *testing.T) {
				h := newAttendanceHarness(t)
				h.mustRun(t, attendanceMessage(t, attendanceExample(t, name, ex.Name)))
				if len(h.reader.committed) != 1 {
					t.Fatalf("the message must be committed past: %d commits", len(h.reader.committed))
				}
				if len(h.dlq.written) != 0 || len(h.store.AttendanceFacts()) != 0 || len(h.store.AdherenceRows()) != 0 {
					t.Fatalf("dead letters %d, attendance facts %d, adherence rows %d: want none",
						len(h.dlq.written), len(h.store.AttendanceFacts()), len(h.store.AdherenceRows()))
				}
				if len(h.observer.outcomes) != 1 || h.observer.outcomes[0] != usecases.OutcomeUnknown || h.observer.applied != 0 {
					t.Fatalf("outcomes %v, applied stamps %d: want one %q and no applied stamp",
						h.observer.outcomes, h.observer.applied, usecases.OutcomeUnknown)
				}
			})
		}
	}
}

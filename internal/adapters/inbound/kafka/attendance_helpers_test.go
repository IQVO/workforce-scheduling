package kafka

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	segmentio "github.com/segmentio/kafka-go"
	"gopkg.in/yaml.v3"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// attendancePinned is the part of workforce-management's own AsyncAPI (testdata/workforce-management.asyncapi.yaml, a byte
// copy held equal to the producer's develop by the pinned-contracts gate) the attendance tests read. Last refreshed to the
// develop that adds PathHeadcountSampled and LabourMoveRecommended to the integration topic (the producer's ADR 0049,
// additive): the two consumed messages are unchanged, and the new ones are named as ignored in attendance_ignored_test.go.
type attendancePinned struct {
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
			Name     string `yaml:"name"`
			Examples []struct {
				Name    string         `yaml:"name"`
				Payload map[string]any `yaml:"payload"`
			} `yaml:"examples"`
		} `yaml:"messages"`
	} `yaml:"components"`
}

func loadAttendancePin(t *testing.T) *attendancePinned {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "workforce-management.asyncapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var s attendancePinned
	if err := yaml.Unmarshal(raw, &s); err != nil {
		t.Fatalf("parse the pinned spec: %v", err)
	}
	return &s
}

// The messages of the producer's integration channel that carry the two facts, and the example each has.
const (
	pinnedStarted        = "AssociateShiftStartedIntegration"
	pinnedEnded          = "AssociateShiftEndedIntegration"
	pinnedShiftPlan      = "ShiftPlanCommitted"
	exampleStarted       = "clockedInAtSite"
	exampleEnded         = "clockedOutAtSite"
	exampleShiftPlanName = "packLineCommitted"
)

// attendanceExample returns a deep copy of the producer's example payload, so a test may break it.
func attendanceExample(t *testing.T, message, name string) map[string]any {
	t.Helper()
	for _, ex := range loadAttendancePin(t).Components.Messages[message].Examples {
		if ex.Name == name {
			var out map[string]any
			raw, err := json.Marshal(ex.Payload)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
			return out
		}
	}
	t.Fatalf("the pinned spec has no example %s/%s", message, name)
	return nil
}

func started(t *testing.T) map[string]any { return attendanceExample(t, pinnedStarted, exampleStarted) }
func ended(t *testing.T) map[string]any   { return attendanceExample(t, pinnedEnded, exampleEnded) }

// attendanceMessage is the Kafka message of an event: the key is the subject, as the producer writes it.
func attendanceMessage(t *testing.T, event map[string]any) segmentio.Message {
	t.Helper()
	m := messageOf(t, event)
	m.Topic = AttendanceTopic
	return m
}

// attendanceHarness is the attendance consumer over the in-memory twin with a fake message source. The clock stands after
// every example of the producer.
type attendanceHarness struct {
	consumer *AttendanceConsumer
	reader   *fakeReader
	dlq      *fakeDLQ
	store    *memory.Store
	observer *recordingObserver
	applier  attendanceApplier
}

var attendanceNow = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

func newAttendanceHarness(t *testing.T) *attendanceHarness {
	t.Helper()
	s := memory.NewStore()
	clock := memory.NewFixedClock(attendanceNow)
	rec := &usecases.RecordAttendance{
		Attendance: s.AttendanceCopy(), Consumed: s.ConsumedEvents(), UoW: s, Clock: clock,
		Adherence: usecases.NewAdherenceProjector(s.Adherence(), s, adherence.DefaultConfig()),
	}
	h := &attendanceHarness{reader: &fakeReader{}, dlq: &fakeDLQ{}, store: s, observer: &recordingObserver{}}
	h.build(rec)
	return h
}

func (h *attendanceHarness) build(apply attendanceApplier) {
	h.applier = apply
	h.consumer = newAttendanceConsumer(h.reader, h.dlq, apply, h.observer, slog.New(slog.DiscardHandler))
	h.consumer.retryInitial, h.consumer.retryMax = time.Millisecond, 4*time.Millisecond
}

// run serves the messages and returns what Run returned once the queue is empty.
func (h *attendanceHarness) run(msgs ...segmentio.Message) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.reader.queue, h.reader.cancel = msgs, cancel
	return h.consumer.Run(ctx)
}

func (h *attendanceHarness) mustRun(t *testing.T, msgs ...segmentio.Message) {
	t.Helper()
	if err := h.run(msgs...); err != nil {
		t.Fatalf("Run = %v", err)
	}
}

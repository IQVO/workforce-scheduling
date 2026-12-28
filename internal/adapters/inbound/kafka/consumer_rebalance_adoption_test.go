package kafka

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	segmentio "github.com/segmentio/kafka-go"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// runner is what the two consumers that carry on through a rebalance have in common for these tests: a reader to script, the logs
// to read, and a way to run the loop over the script.
type scriptedRun struct {
	reader   *scriptedReader
	logs     *bytes.Buffer
	observer *recordingObserver
	run      func(steps ...fetchStep) error
}

func labourPlanScript(t *testing.T) (scriptedRun, segmentio.Message) {
	t.Helper()
	h := newHarness(t)
	s := scriptedRun{reader: &scriptedReader{}, logs: &bytes.Buffer{}, observer: h.observer}
	c := newLabourPlanConsumer(s.reader, h.dlq, h.applier, h.observer, slog.New(slog.NewJSONHandler(s.logs, nil)))
	c.topic = LabourPlanTopic
	s.run = func(steps ...fetchStep) error {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		s.reader.steps, s.reader.cancel = steps, cancel
		return c.Run(ctx)
	}
	return s, messageOf(t, example(t, "LabourPlanCommitted", "namesAScheduledShift"))
}

func attendanceScript(t *testing.T) (scriptedRun, segmentio.Message) {
	t.Helper()
	h := newAttendanceHarness(t)
	s := scriptedRun{reader: &scriptedReader{}, logs: &bytes.Buffer{}, observer: h.observer}
	c := newAttendanceConsumer(s.reader, h.dlq, h.applier, h.observer, slog.New(slog.NewJSONHandler(s.logs, nil)))
	c.topic = AttendanceTopic
	s.run = func(steps ...fetchStep) error {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		s.reader.steps, s.reader.cancel = steps, cancel
		return c.Run(ctx)
	}
	return s, attendanceMessage(t, started(t))
}

func (s scriptedRun) committed() int {
	s.reader.mu.Lock()
	defer s.reader.mu.Unlock()
	return len(s.reader.committed)
}

func forBothConsumers(t *testing.T, check func(t *testing.T, s scriptedRun, msg segmentio.Message)) {
	t.Helper()
	for name, script := range map[string]func(*testing.T) (scriptedRun, segmentio.Message){"labour plan": labourPlanScript, "attendance": attendanceScript} {
		t.Run(name, func(t *testing.T) {
			s, msg := script(t)
			check(t, s, msg)
		})
	}
}

// A rebalance (error 27) of a fetch is a pause, as it is for the projector's consumer: the loop carries on and the message after
// it is applied and committed.
func TestTheLabourPlanAndAttendanceConsumersRideOutARebalanceOnAFetch(t *testing.T) {
	forBothConsumers(t, func(t *testing.T, s scriptedRun, msg segmentio.Message) {
		err := s.run(fetchStep{err: segmentio.RebalanceInProgress}, fetchStep{err: segmentio.RebalanceInProgress}, fetchStep{msg: msg}, fetchStep{err: segmentio.RebalanceInProgress})
		if err != nil {
			t.Fatalf("Run = %v: a rebalance ended the consumer", err)
		}
		if s.committed() != 1 || len(s.observer.outcomes) != 1 {
			t.Fatalf("committed %d, outcomes %v; want the one message applied and committed", s.committed(), s.observer.outcomes)
		}
		if n := strings.Count(s.logs.String(), "consumer group is rebalancing, carrying on"); n != 3 {
			t.Errorf("the rebalance was logged %d times, want 3 (one WARN each)", n)
		}
		if strings.Contains(s.logs.String(), string(msg.Value)) || strings.Contains(s.logs.String(), `"offset"`) {
			t.Errorf("the rebalance line names more than the topic and the operation: %s", s.logs.String())
		}
	})
}

// A rebalance that refuses a commit leaves the message uncommitted; the broker redelivers it and the claim on its event id
// absorbs the replay: the loop does not end and nothing is applied twice.
func TestTheLabourPlanAndAttendanceConsumersRideOutARebalanceOnACommit(t *testing.T) {
	forBothConsumers(t, func(t *testing.T, s scriptedRun, msg segmentio.Message) {
		s.reader.commitErrs = []error{segmentio.RebalanceInProgress}
		if err := s.run(fetchStep{msg: msg}, fetchStep{msg: msg}); err != nil {
			t.Fatalf("Run = %v: a rebalance on a commit ended the consumer", err)
		}
		if s.committed() != 1 || s.observer.count(usecases.OutcomeDuplicate) != 1 {
			t.Fatalf("committed %d, outcomes %v; want the redelivery read as a duplicate and committed once", s.committed(), s.observer.outcomes)
		}
	})
}

// Anything but a rebalance ends the loop with the error, as before: the process exits and the pod restarts.
func TestTheLabourPlanAndAttendanceConsumersStillEndOnAnyOtherFailure(t *testing.T) {
	forBothConsumers(t, func(t *testing.T, s scriptedRun, msg segmentio.Message) {
		if err := s.run(fetchStep{err: errBrokerDown}); !errors.Is(err, errBrokerDown) {
			t.Errorf("a failed fetch ended Run with %v, want the error", err)
		}
	})
	forBothConsumers(t, func(t *testing.T, s scriptedRun, msg segmentio.Message) {
		s.reader.commitErrs = []error{errBrokerDown}
		if err := s.run(fetchStep{msg: msg}); !errors.Is(err, errBrokerDown) {
			t.Errorf("a failed commit ended Run with %v, want the error", err)
		}
	})
}

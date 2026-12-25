package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"

	segmentio "github.com/segmentio/kafka-go"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// The topic the reader subscribes to is a topic the producer produces, and it documents the two messages this consumer
// acts on; the constants it dispatches on are the ones the producer's examples carry.
func TestThePinnedContractCoversTheAttendanceSubscription(t *testing.T) {
	spec := loadAttendancePin(t)
	ch, ok := spec.Channels[AttendanceTopic]
	if !ok || ch.Subscribe == nil {
		t.Fatalf("the reader subscribes to %q but the producer's pinned spec does not produce it", AttendanceTopic)
	}
	var documented []string
	for _, ref := range ch.Subscribe.Message.OneOf {
		documented = append(documented, ref.Ref[strings.LastIndex(ref.Ref, "/")+1:])
	}
	for _, want := range []string{pinnedStarted, pinnedEnded, pinnedShiftPlan} {
		if !contains(documented, want) {
			t.Errorf("the pinned topic does not document %s: %v", want, documented)
		}
	}
	for message, want := range map[string]struct{ typ, schema string }{
		pinnedStarted: {typeShiftStarted, dataSchemaShiftStarted}, pinnedEnded: {typeShiftEnded, dataSchemaShiftEnded},
	} {
		exs := spec.Components.Messages[message].Examples
		if len(exs) == 0 {
			t.Errorf("%s has no example", message)
		}
		for _, ex := range exs {
			if ex.Payload["type"] != want.typ || ex.Payload["dataschema"] != want.schema {
				t.Errorf("%s/%s: type %v dataschema %v, the consumer reads %q and %q", message, ex.Name, ex.Payload["type"], ex.Payload["dataschema"], want.typ, want.schema)
			}
		}
	}
}

// Every classification a message can get, from the producer's own examples: what the consumer counts, whether the message
// goes to the dead-letter topic, and whether its offset is committed (always: nothing blocks the partition).
func TestEveryAttendanceMessageGetsExactlyOneClassification(t *testing.T) {
	cases := []struct {
		name    string
		message func() segmentio.Message
		outcome string // "" for a dead letter
	}{
		{"a start at a site", func() segmentio.Message { return attendanceMessage(t, started(t)) }, usecases.OutcomeApplied},
		{"an end at a site", func() segmentio.Message { return attendanceMessage(t, ended(t)) }, usecases.OutcomeApplied},
		{"a start without a site", func() segmentio.Message {
			return attendanceMessage(t, withData(started(t), map[string]any{"site_code": nil}))
		}, usecases.OutcomeUnmatched},
		{"an end without a site", func() segmentio.Message {
			return attendanceMessage(t, withData(ended(t), map[string]any{"site_code": nil}))
		}, usecases.OutcomeUnmatched},
		{"the analytics example of the same message", func() segmentio.Message {
			return attendanceMessage(t, attendanceExample(t, "AssociateShiftStarted", "associateOnShift"))
		}, ""},
		{"another type of the producer, on the same topic", func() segmentio.Message {
			return attendanceMessage(t, attendanceExample(t, pinnedShiftPlan, exampleShiftPlanName))
		}, usecases.OutcomeUnknown},
		{"a type of nobody we know", func() segmentio.Message {
			e := started(t)
			e["type"] = "com.warehouse.wms.somebody.else.Unrelated"
			return attendanceMessage(t, e)
		}, usecases.OutcomeUnknown},
		{"a dataschema of another version", func() segmentio.Message {
			e := started(t)
			e["dataschema"] = "urn:warehouse:workforce-management:events:AssociateShiftStarted:v2"
			return attendanceMessage(t, e)
		}, ""},
		{"the dataschema of the other message", func() segmentio.Message {
			e := started(t)
			e["dataschema"] = dataSchemaShiftEnded
			return attendanceMessage(t, e)
		}, ""},
		{"no associate_id", func() segmentio.Message {
			return attendanceMessage(t, withData(started(t), map[string]any{"associate_id": nil}))
		}, ""},
		{"a site that is present and empty", func() segmentio.Message {
			return attendanceMessage(t, withData(started(t), map[string]any{"site_code": ""}))
		}, ""},
		{"a site that is not a string", func() segmentio.Message {
			return attendanceMessage(t, withData(started(t), map[string]any{"site_code": 7}))
		}, ""},
		{"an associate with whitespace around it", func() segmentio.Message {
			e := withData(started(t), map[string]any{"associate_id": " A-1001"})
			e["subject"] = " A-1001"
			return attendanceMessage(t, e)
		}, ""},
		{"an associate with a replacement character", func() segmentio.Message {
			e := withData(started(t), map[string]any{"associate_id": "A-\uFFFD1"})
			e["subject"] = "A-\uFFFD1"
			return attendanceMessage(t, e)
		}, ""},
		{"a site with a replacement character", func() segmentio.Message {
			return attendanceMessage(t, withData(started(t), map[string]any{"site_code": "WH\uFFFD"}))
		}, ""},
		{"a subject that is another associate", func() segmentio.Message {
			e := started(t)
			e["subject"] = "A-2002"
			return attendanceMessage(t, e)
		}, ""},
		{"a key that is another associate", func() segmentio.Message {
			m := attendanceMessage(t, started(t))
			m.Key = []byte("A-2002")
			return m
		}, ""},
		{"no time", func() segmentio.Message {
			e := started(t)
			delete(e, "time")
			return attendanceMessage(t, e)
		}, ""},
		{"a time 30 minutes ahead of the clock", func() segmentio.Message {
			e := started(t)
			e["time"] = "2026-12-21T09:30:00Z"
			return attendanceMessage(t, e)
		}, usecases.OutcomeClamped},
		{"a time 61 minutes ahead of the clock", func() segmentio.Message {
			e := started(t)
			e["time"] = "2026-12-21T10:01:00Z"
			return attendanceMessage(t, e)
		}, ""},
		{"not json", func() segmentio.Message {
			return segmentio.Message{Topic: AttendanceTopic, Key: []byte("A-1001"), Value: []byte("{nope")}
		}, ""},
		{"json that is not a cloud event", func() segmentio.Message {
			return segmentio.Message{Topic: AttendanceTopic, Key: []byte("A-1001"), Value: []byte(`{"hello":"world"}`)}
		}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newAttendanceHarness(t)
			h.mustRun(t, c.message())
			if len(h.reader.committed) != 1 {
				t.Fatalf("the message must be committed past: %d commits", len(h.reader.committed))
			}
			if c.outcome == "" {
				if len(h.dlq.written) != 1 || h.observer.count(usecases.OutcomePoison) != 1 || len(h.observer.outcomes) != 1 {
					t.Fatalf("a poison message: dead letters %d, outcomes %v", len(h.dlq.written), h.observer.outcomes)
				}
				return
			}
			if len(h.dlq.written) != 0 || len(h.observer.outcomes) != 1 || h.observer.outcomes[0] != c.outcome {
				t.Fatalf("outcome %v, dead letters %d, want %q", h.observer.outcomes, len(h.dlq.written), c.outcome)
			}
		})
	}
}

// A dead letter carries the raw message and says where it was read, why it failed and when; the cause is bounded and has no
// line break.
func TestAnAttendanceDeadLetterCarriesTheRawMessageAndABoundedReason(t *testing.T) {
	h := newAttendanceHarness(t)
	bad := attendanceMessage(t, withData(started(t), map[string]any{"associate_id": 5, "padding": strings.Repeat("p", 600_000)}))
	h.mustRun(t, bad)
	got := h.dlq.written[0]
	if string(got.Value) != string(bad.Value) || string(got.Key) != string(bad.Key) {
		t.Fatal("the dead letter must be the raw message")
	}
	headers := map[string]string{}
	added := 0
	for _, hd := range got.Headers {
		headers[hd.Key] = string(hd.Value)
		added += len(hd.Key) + len(hd.Value)
	}
	cause := headers["x-dlq-error"]
	if headers["x-dlq-source-topic"] != AttendanceTopic || headers["x-dlq-failed-at"] == "" || cause == "" {
		t.Fatalf("headers = %v", headers)
	}
	if added >= 4096 || len(cause) > MaxCauseBytes+len(CauseMarker) || !utf8.ValidString(cause) || strings.ContainsAny(cause, "\r\n") {
		t.Fatalf("the headers are %d bytes, the cause %d bytes (valid %v)", added, len(cause), utf8.ValidString(cause))
	}
}

// A store that is down is the environment's fault: the message is retried until it is applied, never dead-lettered, and its
// offset is committed only after the apply. The wait between two attempts doubles up to the cap and stays there.
func TestATransientFailureOfTheAttendanceIsRetriedAndNeverDeadLettered(t *testing.T) {
	h := newAttendanceHarness(t)
	broken := &brokenAttendance{real: h.applier, err: fmt.Errorf("begin unit of work: %w", errStore), failures: 5}
	h.build(broken)
	rec := newCRLFRecorder()
	h.consumer.logger = slog.New(rec)
	h.mustRun(t, attendanceMessage(t, started(t)))
	if len(h.dlq.written) != 0 {
		t.Fatal("a transient failure was dead-lettered")
	}
	if broken.calls != 6 || h.observer.count(usecases.OutcomeRetried) != 5 || h.observer.count(usecases.OutcomeApplied) != 1 || len(h.reader.committed) != 1 {
		t.Fatalf("calls %d, outcomes %v, commits %d", broken.calls, h.observer.outcomes, len(h.reader.committed))
	}
	if got := strings.Join(rec.values("retry_in"), ","); got != "1ms,2ms,4ms,4ms,4ms" {
		t.Fatalf("waits = %s, want 1ms,2ms,4ms,4ms,4ms", got)
	}
	if h.observer.applied != 1 {
		t.Fatalf("applied stamps %d, want 1", h.observer.applied)
	}
}

// A write the store refuses because of the data itself is permanent: it goes to the dead-letter topic at once.
func TestAnAttendanceTheStoreRefusesIsDeadLetteredAtOnce(t *testing.T) {
	h := newAttendanceHarness(t)
	broken := &brokenAttendance{real: h.applier, err: fmt.Errorf("%w: value out of range", ports.ErrStoreRejected), failures: 100}
	h.build(broken)
	h.mustRun(t, attendanceMessage(t, started(t)))
	if broken.calls != 1 || len(h.dlq.written) != 1 || len(h.reader.committed) != 1 || h.observer.count(usecases.OutcomePoison) != 1 {
		t.Fatalf("calls %d, dead letters %d, commits %d, outcomes %v", broken.calls, len(h.dlq.written), len(h.reader.committed), h.observer.outcomes)
	}
}

// A failure nobody recognises is held, not parked: the partition waits, and when the consumer stops the message is left
// uncommitted for the next start.
func TestAnUnclassifiableAttendanceFailureHoldsThePartitionUntilTheConsumerStops(t *testing.T) {
	h := newAttendanceHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	h.build(&brokenAttendance{real: h.applier, err: errors.New("something nobody foresaw"), failures: 100, stopOn: 3, cancel: cancel})
	h.reader.queue, h.reader.cancel = []segmentio.Message{attendanceMessage(t, started(t)), attendanceMessage(t, ended(t))}, cancel
	if err := h.consumer.Run(ctx); err != nil {
		t.Fatalf("Run = %v: a stop is a clean stop", err)
	}
	if len(h.dlq.written) != 0 || len(h.reader.committed) != 0 || len(h.reader.queue) != 1 || h.observer.count(usecases.OutcomeRetried) < 2 {
		t.Fatalf("dead letters %d, commits %d, queue %d, outcomes %v", len(h.dlq.written), len(h.reader.committed), len(h.reader.queue), h.observer.outcomes)
	}
}

// A commit or a dead-letter write that fails ends the loop with the error: the supervisor counts it and the process exits.
func TestAnAttendanceCommitOrDeadLetterFailureEndsTheLoop(t *testing.T) {
	h := newAttendanceHarness(t)
	h.reader.commitErr = errors.New("commit: broker gone")
	if err := h.run(attendanceMessage(t, started(t))); err == nil || !strings.Contains(err.Error(), "broker gone") {
		t.Fatalf("a failed commit returned %v", err)
	}
	h = newAttendanceHarness(t)
	h.dlq.err = errors.New("dlq down")
	if err := h.run(segmentio.Message{Topic: AttendanceTopic, Key: []byte("A-1001"), Value: []byte("{nope")}); err == nil || !strings.Contains(err.Error(), "dead-letter") {
		t.Fatalf("a failed dead-letter write returned %v", err)
	}
	if len(h.reader.committed) != 0 {
		t.Fatal("a message that could not be dead-lettered was committed past")
	}
}

// The reason that reaches the log is event-derived text: no raw line break may get there.
func TestAnAttendanceDeadLetterLogsNoLineBreakOfTheEvent(t *testing.T) {
	h := newAttendanceHarness(t)
	rec := newCRLFRecorder()
	h.consumer.logger = slog.New(rec)
	e := started(t)
	e["dataschema"] = "urn:x" + crlfForged
	h.mustRun(t, attendanceMessage(t, e))
	if len(h.dlq.written) != 1 {
		t.Fatal("the message was not dead-lettered")
	}
	for _, key := range []string{"reason"} {
		vals := rec.values(key)
		if len(vals) == 0 {
			t.Fatalf("no %s was logged", key)
		}
		for _, v := range vals {
			if strings.ContainsAny(v, "\r\n") {
				t.Errorf("%s = %q carries a line break", key, v)
			}
		}
	}
}

// The two facts reach the copy and move the row; the same id again changes nothing.
func TestAnAttendanceRedeliveryChangesNothing(t *testing.T) {
	h := newAttendanceHarness(t)
	m := attendanceMessage(t, started(t))
	h.mustRun(t, m, m, attendanceMessage(t, ended(t)))
	if h.observer.count(usecases.OutcomeApplied) != 2 || h.observer.count(usecases.OutcomeDuplicate) != 1 || len(h.dlq.written) != 0 {
		t.Fatalf("outcomes %v, dead letters %d", h.observer.outcomes, len(h.dlq.written))
	}
	if got := len(h.store.AttendanceFacts()); got != 2 {
		t.Fatalf("the copy holds %d facts, want 2", got)
	}
}

// The group is the one the consumer was built with.
func TestTheAttendanceConsumerReportsItsGroup(t *testing.T) {
	c := NewAttendanceConsumer([]string{"k:9092"}, AttendanceTopic, "workforce-scheduling-attendance", &usecases.RecordAttendance{}, nil, nil)
	if c.Group() != "workforce-scheduling-attendance" || c.topic != AttendanceTopic || AttendanceTopic+AttendanceDLQTopicSuffix != "warehouse.workforce.events.dlq" {
		t.Fatalf("group %q topic %q", c.Group(), c.topic)
	}
}

// brokenAttendance fails the first failures calls with err, then forwards to the real use case: a store that is down for a
// while. stopOn, when set, cancels the consumer on that call.
type brokenAttendance struct {
	real     attendanceApplier
	err      error
	failures int
	stopOn   int
	cancel   context.CancelFunc
	calls    int
}

func (b *brokenAttendance) Execute(ctx context.Context, r adherence.Record) (string, error) {
	b.calls++
	if b.stopOn > 0 && b.calls >= b.stopOn {
		b.cancel()
	}
	if b.calls <= b.failures {
		return "", b.err
	}
	return b.real.Execute(ctx, r)
}

// The key is the associate but the CloudEvents subject names another one: the pinned producer contract says both are the
// associate id, so the message is dead-lettered (the subject is compared on its own, not only together with the key).
func TestASubjectThatIsAnotherAssociateIsPoisonEvenWhenTheKeyIsRight(t *testing.T) {
	h := newAttendanceHarness(t)
	e := started(t)
	m := attendanceMessage(t, e) // key = subject = the associate of the example
	e["subject"] = "A-2002"
	bad := attendanceMessage(t, e)
	bad.Key = m.Key // the key stays the associate
	h.mustRun(t, bad)
	if len(h.dlq.written) != 1 {
		t.Fatalf("a subject that is not the associate was applied: dead letters %d, outcomes %v", len(h.dlq.written), h.observer.outcomes)
	}
}

// A fact ahead of the clock by less than the skew is applied: it counts under its own label and moves the gauge of the last
// applied fact like any applied one, so a silent consumer is not mistaken for one that only sees skewed clocks.
func TestAClampedFactIsCountedAndStampsTheLastApplied(t *testing.T) {
	h := newAttendanceHarness(t)
	e := started(t)
	e["time"] = "2026-12-21T09:30:00Z"
	h.mustRun(t, attendanceMessage(t, e))
	if len(h.dlq.written) != 0 || h.observer.count(usecases.OutcomeClamped) != 1 || h.observer.applied != 1 || len(h.reader.committed) != 1 {
		t.Fatalf("dead letters %d, outcomes %v, applied stamps %d, commits %d", len(h.dlq.written), h.observer.outcomes, h.observer.applied, len(h.reader.committed))
	}
}

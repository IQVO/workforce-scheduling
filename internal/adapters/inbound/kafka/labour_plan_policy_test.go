package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	segmentio "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
)

// brokenApplier fails the first failures calls with err, then forwards to the real use case: a store that is down for a
// while.
type brokenApplier struct {
	real     labourPlanApplier
	err      error
	failures int
	mu       sync.Mutex
	calls    int
}

func (b *brokenApplier) Execute(ctx context.Context, id string, r coverage.Requirement) (string, error) {
	b.mu.Lock()
	b.calls++
	fail := b.calls <= b.failures
	b.mu.Unlock()
	if fail {
		return "", b.err
	}
	return b.real.Execute(ctx, id, r)
}

func plan(t *testing.T, version int) segmentio.Message {
	t.Helper()
	return messageOf(t, withData(example(t, "LabourPlanCommitted", "namesAScheduledShift"), map[string]any{"version": version}))
}

// A store that is down is the environment's fault: the message is retried until it is applied, never dead-lettered,
// and its offset is committed only after the apply.
func TestATransientFailureIsRetriedAndNeverDeadLettered(t *testing.T) {
	h := newHarness(t)
	broken := &brokenApplier{real: h.applier, err: fmt.Errorf("begin unit of work: %w", errStore), failures: 4}
	h.build(t, broken)
	h.mustRun(t, plan(t, 1))
	if len(h.dlq.written) != 0 {
		t.Fatal("a transient failure was dead-lettered")
	}
	if broken.calls != 5 || h.observer.count(usecases.OutcomeRetried) != 4 || h.observer.count(usecases.OutcomeApplied) != 1 {
		t.Fatalf("calls %d, outcomes %v", broken.calls, h.observer.outcomes)
	}
	if len(h.reader.committed) != 1 {
		t.Fatalf("committed %d, want 1 once applied", len(h.reader.committed))
	}
	if h.row(t, namedShift, "PICK").Required != 15 {
		t.Fatal("the retried message was not applied")
	}
}

// The wait between two attempts doubles up to the cap and stays there.
func TestTheBackoffGrowsToTheCapAndStaysThere(t *testing.T) {
	h := newHarness(t)
	rec := newCRLFRecorder()
	h.build(t, &brokenApplier{real: h.applier, err: errStore, failures: 5})
	h.consumer.logger = slog.New(rec)
	h.mustRun(t, plan(t, 1))
	if got := strings.Join(rec.values("retry_in"), ","); got != "1ms,2ms,4ms,4ms,4ms" {
		t.Fatalf("waits = %s, want 1ms,2ms,4ms,4ms,4ms", got)
	}
}

// A failure nobody recognises is held, not parked: the partition waits, the failure is retried and counted, and when
// the consumer stops the message is left uncommitted for the next start.
func TestAnUnclassifiableFailureHoldsThePartitionUntilTheConsumerStops(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	broken := &stoppingApplier{err: errors.New("something nobody foresaw"), stopAfter: 3, cancel: cancel}
	h.build(t, broken)
	h.reader.queue, h.reader.cancel = []segmentio.Message{plan(t, 1), plan(t, 2)}, cancel
	if err := h.consumer.Run(ctx); err != nil {
		t.Fatalf("Run = %v: a stop is a clean stop", err)
	}
	if len(h.dlq.written) != 0 || len(h.reader.committed) != 0 {
		t.Fatalf("dead letters %d, commits %d: the held message must stay uncommitted and the next one unread", len(h.dlq.written), len(h.reader.committed))
	}
	if len(h.reader.queue) != 1 || h.observer.count(usecases.OutcomeRetried) < 2 {
		t.Fatalf("queue %d, outcomes %v", len(h.reader.queue), h.observer.outcomes)
	}
}

type stoppingApplier struct {
	err       error
	stopAfter int
	calls     int
	cancel    context.CancelFunc
}

func (s *stoppingApplier) Execute(context.Context, string, coverage.Requirement) (string, error) {
	s.calls++
	if s.calls >= s.stopAfter {
		s.cancel()
	}
	return "", s.err
}

// A write the store refuses because of the data itself is permanent: it goes to the dead-letter topic at once.
func TestARefusalOfTheDataIsDeadLetteredAtOnce(t *testing.T) {
	h := newHarness(t)
	broken := &brokenApplier{real: h.applier, err: fmt.Errorf("%w: value out of range", ports.ErrStoreRejected), failures: 100}
	h.build(t, broken)
	h.mustRun(t, plan(t, 1))
	if broken.calls != 1 || len(h.dlq.written) != 1 || len(h.reader.committed) != 1 || h.observer.count(usecases.OutcomePoison) != 1 {
		t.Fatalf("calls %d, dead letters %d, commits %d", broken.calls, len(h.dlq.written), len(h.reader.committed))
	}
}

// A shutdown that interrupts an apply is never mistaken for poison: nothing is dead-lettered or committed.
func TestAShutdownMidApplyIsNeverDeadLettered(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	h.build(t, &cancellingApplier{cancel: cancel})
	h.reader.queue, h.reader.cancel = []segmentio.Message{plan(t, 1)}, cancel
	if err := h.consumer.Run(ctx); err != nil {
		t.Fatalf("Run = %v", err)
	}
	if len(h.dlq.written) != 0 || len(h.reader.committed) != 0 {
		t.Fatalf("dead letters %d, commits %d", len(h.dlq.written), len(h.reader.committed))
	}
}

type cancellingApplier struct{ cancel context.CancelFunc }

func (c *cancellingApplier) Execute(ctx context.Context, _ string, _ coverage.Requirement) (string, error) {
	c.cancel()
	return "", fmt.Errorf("begin: %w", ctx.Err())
}

// A dead-letter write that fails stops the loop with the error: the offset is not committed, so the message is
// redelivered, never lost.
func TestAFailedDeadLetterWriteStopsTheLoopWithoutCommitting(t *testing.T) {
	h := newHarness(t)
	h.dlq.err = errors.New("broker unreachable")
	err := h.run(t, segmentio.Message{Topic: LabourPlanTopic, Value: []byte("garbage")})
	if err == nil || !strings.Contains(err.Error(), "dead-letter") || len(h.reader.committed) != 0 {
		t.Fatalf("Run = %v, commits %d", err, len(h.reader.committed))
	}
}

func TestAFailedCommitStopsTheLoop(t *testing.T) {
	h := newHarness(t)
	h.reader.commitErr = errors.New("coordinator gone")
	if err := h.run(t, plan(t, 1)); err == nil || !strings.Contains(err.Error(), "coordinator") {
		t.Fatalf("Run = %v", err)
	}
}

func TestACancelledWaitIsACleanStop(t *testing.T) {
	h := newHarness(t)
	h.consumer.wait = topicWait{brokers: []string{"x"}, topics: []string{LabourPlanTopic}, logger: slog.New(slog.DiscardHandler),
		probe: func(context.Context, []string, []string) (map[string]bool, error) { return nil, errStore }}
	ctx, cancel := context.WithCancel(context.Background())
	h.consumer.wait.sleep = func(context.Context, time.Duration) error { cancel(); return ctx.Err() }
	if err := h.consumer.Run(ctx); err != nil {
		t.Fatalf("Run = %v", err)
	}
}

// The log hygiene of the consumer: no attribute of any record carries a line break an event put there.
func TestTheConsumerLogsNoEventDerivedLineBreaks(t *testing.T) {
	rec := newCRLFRecorder()
	h := newHarness(t)
	h.consumer.logger = slog.New(rec)
	forged := crlfForged
	bad := messageOf(t, withData(example(t, "LabourPlanCommitted", "namesAScheduledShift"), map[string]any{"heads_source": "x" + forged}))
	h.mustRun(t, bad)
	ctx := context.Background()
	if err := h.consumer.deadLetterLabourPlan(ctx, trace.SpanFromContext(ctx), segmentio.Message{Topic: "t" + forged, Key: []byte("k" + forged), Value: []byte("v")}, errors.New("refused"+forged)); err != nil {
		t.Fatal(err)
	}
	broken := &brokenApplier{real: h.applier, err: errors.New("down" + forged), failures: 1}
	h.build(t, broken)
	h.consumer.logger = slog.New(rec)
	h.reader.committed = nil
	h.mustRun(t, plan(t, 1))
	rec.assertNoLineBreaks(t, 3)
}

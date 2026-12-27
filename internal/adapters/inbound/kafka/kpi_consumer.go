package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	segmentio "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/producespan"
	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

// The backoff between two attempts to apply one message (the claim and the fact are one transaction, so a failed attempt rolls
// both back and the retry is safe). A failure that is not the message's fault is retried for as long as the consumer lives,
// never parked: a lost event would leave a figure wrong for good.
const (
	kpiRetryInitial = 500 * time.Millisecond
	kpiRetryMax     = 30 * time.Second
)

// kpiApplier applies one decoded fact; *usecases.ProjectKPI is the one that ships.
type kpiApplier interface {
	Execute(ctx context.Context, ev repository.KPIEvent, fact kpi.Fact) (string, error)
}

var _ kpiApplier = (*usecases.ProjectKPI)(nil)

// KPIConsumer feeds the KPI projection from this service's own events, on a stable, shared consumer group
// (ANALYTICS_CONSUMER_GROUP) reading from the earliest offset, so a new group, or a rebuilt database, replays the whole
// topic. Each message is applied before its offset is committed (at-least-once); the claim on the CloudEvents id makes a
// redelivery a no-op and the version guard keeps the highest version per key, whatever the order. A type the projection does
// not fold is committed past without a trace. A message that is not a valid CloudEvents event or that breaks the contract
// is dead-lettered to <topic>.dlq, counted as poison and committed past: it never stops the loop and never blocks the
// partition. A message the database could not take for a reason of its own is NOT dead-lettered: it is retried with a capped
// backoff and its offset stays uncommitted until it is applied. A consumer-group rebalance (error 27 of a fetch or a commit)
// is a pause: the loop carries on (ADR 0021).
type KPIConsumer struct {
	// reader, when set, is used as-is (unit tests inject one); nil means Run builds the real reader, after the topic wait.
	reader   labourPlanReader
	dlq      labourPlanDLQ
	apply    kpiApplier
	observer ports.ConsumerObserver
	logger   *slog.Logger
	now      func() time.Time

	// retryInitial and retryMax shape the backoff between two attempts to apply one message; tests shorten them.
	retryInitial, retryMax time.Duration

	topic string
	lazy  lazyReader
	wait  topicWait
}

// NewKPIConsumer reads topic from brokers under group, starting a new group at the earliest offset. An empty group is a
// programming error: the composition root refuses to start without ANALYTICS_CONSUMER_GROUP. observer may be nil. Nothing
// dials Kafka and no group joins here: the reader is built by Run once the topic exists.
func NewKPIConsumer(brokers []string, topic, group string, apply kpiApplier, observer ports.ConsumerObserver, logger *slog.Logger) *KPIConsumer {
	c := newKPIConsumer(nil, newLabourPlanDLQWriter(brokers, topic+KPIDLQTopicSuffix), apply, observer, logger)
	c.topic = topic
	c.lazy = lazyReader{brokers: brokers, topic: topic, groupID: group}
	c.wait = newTopicWait(brokers, topic, c.logger)
	return c
}

func newKPIConsumer(reader labourPlanReader, dlq labourPlanDLQ, apply kpiApplier, observer ports.ConsumerObserver, logger *slog.Logger) *KPIConsumer {
	if logger == nil {
		logger = slog.Default()
	}
	return &KPIConsumer{reader: reader, dlq: dlq, apply: apply, observer: observer, logger: logger, now: time.Now,
		retryInitial: kpiRetryInitial, retryMax: kpiRetryMax, topic: KPITopic}
}

// Group is the consumer group this consumer joins: the value of ANALYTICS_CONSUMER_GROUP it was built with.
func (c *KPIConsumer) Group() string { return c.lazy.groupID }

// Run first waits for the topic to exist and only then builds the reader and joins the group. It consumes until ctx is
// cancelled (a clean stop, nil, also while still waiting) or a commit or dead-letter write fails for a reason other than a
// rebalance. A message interrupted by cancellation is left uncommitted and redelivered on the next start.
func (c *KPIConsumer) Run(ctx context.Context) error {
	if err := c.wait.await(ctx); err != nil {
		if ctx.Err() != nil {
			return nil // stopped while waiting for the topic: a clean stop
		}
		return err
	}
	if c.reader == nil {
		c.lazy.open()
	}
	for {
		msg, err := c.current().FetchMessage(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return nil
			}
			if rideOutRebalance(ctx, c.logger, c.topic, opFetch, err) {
				continue
			}
			return err
		}
		if err := c.handleFetched(ctx, msg); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
}

func (c *KPIConsumer) current() labourPlanReader {
	if c.reader != nil {
		return c.reader
	}
	return c.lazy.get()
}

// Close releases the reader (the injected one, or the one Run built; none before Run is a no-op) and the dead-letter writer.
func (c *KPIConsumer) Close() error {
	var readerErr error
	if c.reader != nil {
		readerErr = c.reader.Close()
	} else {
		readerErr = c.lazy.close()
	}
	return errors.Join(readerErr, c.dlq.Close())
}

// handleFetched decodes msg once, ignores every other type, applies a fact and commits the offset. A decode or contract
// failure, and a write the store refuses because of the data (SQLSTATE class 22 or 23), is dead-lettered at once: no retry
// can fix it. Any other apply failure is retried until it succeeds or the consumer is stopped: it is never dead-lettered and
// its offset is never committed before it is applied.
func (c *KPIConsumer) handleFetched(ctx context.Context, msg segmentio.Message) (failure error) {
	ctx, span := startLabourPlanSpan(ctx, msg)
	defer span.End()
	defer func() {
		if failure != nil && ctx.Err() == nil {
			span.SetStatus(codes.Error, "message not committed")
		}
	}()

	m, err := decodeKPI(msg.Value)
	if err != nil {
		return c.deadLetter(ctx, span, msg, err)
	}
	if m == nil {
		c.observe(ctx, usecases.OutcomeUnknown)
		return c.commit(ctx, msg)
	}
	outcome, err := c.applyWithRetry(ctx, m)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err() // shutting down: never dead-letter a message only cancellation interrupted
		}
		return c.deadLetter(ctx, span, msg, err)
	}
	c.observe(ctx, outcome)
	if outcome == usecases.OutcomeApplied && c.observer != nil {
		c.observer.Applied(ctx, c.now())
	}
	return c.commit(ctx, msg)
}

// commit commits the offset of msg. A rebalance that refuses it is not a failure: the message stays uncommitted, is
// redelivered, and the claim on its id makes the second application a no-op.
func (c *KPIConsumer) commit(ctx context.Context, msg segmentio.Message) error {
	err := c.current().CommitMessages(ctx, msg)
	if err != nil && rideOutRebalance(ctx, c.logger, c.topic, opCommit, err) {
		return nil
	}
	return err
}

func (c *KPIConsumer) observe(ctx context.Context, outcome string) {
	if c.observer != nil {
		c.observer.MessageHandled(ctx, outcome)
	}
}

// applyWithRetry runs the apply until it succeeds, with a backoff that grows to a cap, for as long as ctx lives. It gives up
// at once, returning the error, only when no retry can help.
func (c *KPIConsumer) applyWithRetry(ctx context.Context, m *kpiMessage) (string, error) {
	wait := c.retryInitial
	for attempt := 1; ; attempt++ {
		outcome, err := c.apply.Execute(ctx, m.event, m.fact)
		if err == nil {
			return outcome, nil
		}
		if usecases.IsPermanentKPI(err) || ctx.Err() != nil {
			return "", err
		}
		c.observe(ctx, usecases.OutcomeRetried)
		reason := strings.ReplaceAll(strings.ReplaceAll(BoundCause(errors.New(errdesc.Describe(err))), "\r", ""), "\n", "")
		c.logger.WarnContext(ctx, "kpi: applying the message failed, retrying; the offset stays uncommitted",
			"attempt", attempt, "retry_in", wait, "error", reason)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
		wait = min(2*wait, c.retryMax)
	}
}

// deadLetter records cause, writes the raw message (plus error headers) to the dead-letter topic, counts it as poison and
// commits past it. The reason that reaches the log is event-derived text, so its line breaks are stripped here, in this
// function, before the logger sees it.
func (c *KPIConsumer) deadLetter(ctx context.Context, span trace.Span, msg segmentio.Message, cause error) error {
	reason := strings.ReplaceAll(strings.ReplaceAll(BoundCause(cause), "\r", ""), "\n", "")
	// The dead letter keeps the cause; the log and the span must not quote its values.
	shown := strings.ReplaceAll(strings.ReplaceAll(BoundCause(errors.New(errdesc.Describe(cause))), "\r", ""), "\n", "")
	span.RecordError(errors.New(shown))
	span.SetStatus(codes.Error, shown)
	c.logger.ErrorContext(ctx, "kpi: sending message to the dead-letter topic",
		"dlq_topic", c.topic+KPIDLQTopicSuffix, "offset", msg.Offset, "partition", msg.Partition, "reason", shown)
	dead := segmentio.Message{Key: msg.Key, Value: msg.Value, Headers: dlqHeaders(msg, reason, c.now())}
	sendCtx, end := producespan.Start(ctx, c.topic+KPIDLQTopicSuffix, &dead)
	err := c.dlq.WriteMessages(sendCtx, dead)
	end(err)
	if err != nil {
		return fmt.Errorf("kpi: publish to dead-letter topic: %w", err)
	}
	c.observe(ctx, usecases.OutcomePoison)
	return c.commit(ctx, msg)
}

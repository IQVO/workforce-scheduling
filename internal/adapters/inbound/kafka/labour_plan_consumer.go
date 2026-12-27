package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	segmentio "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/producespan"
	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
)

// tracerName identifies this adapter's instrumentation scope.
const tracerName = "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/kafka"

// The backoff between two attempts to apply one message (claim, save, recompute and events: one unit of work, so a
// failed attempt rolls everything back and the retry is safe). A failure that is not the message's fault (the
// database is unreachable, a timeout, a failover) is retried for as long as the consumer lives, never parked: a lost
// plan would leave the coverage wrong. The wait grows from the initial interval to the cap and stays there.
const (
	labourPlanRetryInitial = 500 * time.Millisecond
	labourPlanRetryMax     = 30 * time.Second
)

// dlqRequiredAcks makes a dead-letter write wait for every in-sync replica.
const dlqRequiredAcks = segmentio.RequireAll

// labourPlanReader is the subset of *segmentio.Reader the consumer uses, so tests can drive the loop without a broker.
type labourPlanReader interface {
	FetchMessage(ctx context.Context) (segmentio.Message, error)
	CommitMessages(ctx context.Context, msgs ...segmentio.Message) error
	Close() error
}

// labourPlanDLQ is the subset of *segmentio.Writer the dead-letter path uses.
type labourPlanDLQ interface {
	WriteMessages(ctx context.Context, msgs ...segmentio.Message) error
	Close() error
}

// labourPlanApplier applies one decoded plan; *usecases.RecordLabourRequirement is the one that ships.
type labourPlanApplier interface {
	Execute(ctx context.Context, eventId string, r coverage.Requirement) (string, error)
}

// LabourPlanConsumer keeps the local copy of warehouse-planning's LabourPlanCommitted, and the coverage it feeds, on
// a stable, shared consumer group (LABOUR_PLAN_CONSUMER_GROUP; unset means the consumer is not started). Each message
// is applied before its offset is committed (at-least-once); the claim on the CloudEvents id makes a redelivery a
// no-op and the version guard keeps the highest version per plan. A message that is not a valid CloudEvents event or
// that breaks the published contract is dead-lettered to <topic>.dlq, counted as poison and committed past: it never
// stops the loop and never blocks the partition. A message the database could not take for a reason of its own (it
// is down, slow or failing over) is NOT dead-lettered: it is retried with a capped backoff and its offset stays
// uncommitted until it is applied. A failure that is neither the data's nor recognisably the environment's is
// treated as the environment's, so it holds the partition, retried and logged, until the cause is fixed: parking
// it would lose a plan silently (ADR 0014).
type LabourPlanConsumer struct {
	// reader, when set, is used as-is (unit tests inject one); nil means Run builds the real reader, after the topic
	// wait.
	reader   labourPlanReader
	dlq      labourPlanDLQ
	apply    labourPlanApplier
	observer ports.ConsumerObserver
	logger   *slog.Logger
	now      func() time.Time

	// retryInitial and retryMax shape the backoff between two attempts to apply one message; tests shorten them.
	retryInitial, retryMax time.Duration

	topic string
	lazy  lazyReader // builds the real reader after the wait
	wait  topicWait  // no group join before the topic exists
}

// NewLabourPlanConsumer reads topic from brokers under group, starting a new group at the earliest offset so a
// fresh copy sees the whole history. An empty group is a programming error: the composition root starts no consumer
// without LABOUR_PLAN_CONSUMER_GROUP. observer may be nil. Nothing dials Kafka and no group joins here: the reader is
// built by Run once the topic exists.
func NewLabourPlanConsumer(brokers []string, topic, group string, apply labourPlanApplier, observer ports.ConsumerObserver, logger *slog.Logger) *LabourPlanConsumer {
	c := newLabourPlanConsumer(nil, newLabourPlanDLQWriter(brokers, topic+LabourPlanDLQTopicSuffix), apply, observer, logger)
	c.topic = topic
	c.lazy = lazyReader{brokers: brokers, topic: topic, groupID: group}
	c.wait = newTopicWait(brokers, topic, c.logger)
	return c
}

func newLabourPlanConsumer(reader labourPlanReader, dlq labourPlanDLQ, apply labourPlanApplier, observer ports.ConsumerObserver, logger *slog.Logger) *LabourPlanConsumer {
	if logger == nil {
		logger = slog.Default()
	}
	return &LabourPlanConsumer{reader: reader, dlq: dlq, apply: apply, observer: observer, logger: logger, now: time.Now,
		retryInitial: labourPlanRetryInitial, retryMax: labourPlanRetryMax, topic: LabourPlanTopic}
}

// The use case that ships is the applier the consumer drives.
var _ labourPlanApplier = (*usecases.RecordLabourRequirement)(nil)

// Group is the consumer group this consumer joins: the value of LABOUR_PLAN_CONSUMER_GROUP it was built with.
func (c *LabourPlanConsumer) Group() string { return c.lazy.groupID }

// newLabourPlanDLQWriter builds the synchronous dead-letter writer: the rarely written topic is auto-created, a 10ms
// batch (the 1s default would cap a synchronous write at one message a second) and acks from every in-sync replica.
func newLabourPlanDLQWriter(brokers []string, topic string) *segmentio.Writer {
	return &segmentio.Writer{
		Addr:                   segmentio.TCP(brokers...),
		Topic:                  topic,
		AllowAutoTopicCreation: true,
		BatchTimeout:           10 * time.Millisecond,
		RequiredAcks:           dlqRequiredAcks,
	}
}

// Run first waits for the topic to exist and only then builds the reader and joins the group. It consumes until ctx
// is cancelled (a clean stop, nil, also while still waiting) or a commit or dead-letter write fails. A message
// interrupted by cancellation is left uncommitted and redelivered on the next start.
func (c *LabourPlanConsumer) Run(ctx context.Context) error {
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

// current returns the reader in use: the injected one, else the one Run built.
func (c *LabourPlanConsumer) current() labourPlanReader {
	if c.reader != nil {
		return c.reader
	}
	return c.lazy.get()
}

// Close releases the reader (the injected one, or the one Run built; none before Run is a no-op) and the
// dead-letter writer.
func (c *LabourPlanConsumer) Close() error {
	var readerErr error
	if c.reader != nil {
		readerErr = c.reader.Close()
	} else {
		readerErr = c.lazy.close()
	}
	return errors.Join(readerErr, c.dlq.Close())
}

// handleFetched decodes msg once, ignores every other type, applies a LabourPlanCommitted and commits the offset. A
// decode or contract failure, and a write the store refuses because of the data (SQLSTATE class 22 or 23), is
// dead-lettered at once: no retry can fix it. Any other apply failure is retried until it succeeds or the consumer
// is stopped: it is never dead-lettered and its offset is never committed before it is applied.
func (c *LabourPlanConsumer) handleFetched(ctx context.Context, msg segmentio.Message) (failure error) {
	ctx, span := startLabourPlanSpan(ctx, msg)
	defer span.End()
	defer func() {
		if failure != nil && ctx.Err() == nil {
			span.SetStatus(codes.Error, "message not committed")
		}
	}()

	m, err := decodeLabourPlan(msg.Value, msg.Key)
	if err != nil {
		return c.deadLetterLabourPlan(ctx, span, msg, err)
	}
	if !m.relevant {
		c.observe(ctx, usecases.OutcomeUnknown)
		return c.commit(ctx, msg)
	}
	outcome, err := c.applyWithRetry(ctx, m)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err() // shutting down: never dead-letter a message only cancellation interrupted
		}
		return c.deadLetterLabourPlan(ctx, span, msg, err)
	}
	c.observe(ctx, outcome)
	if outcome == usecases.OutcomeApplied || outcome == usecases.OutcomeUnmatched {
		c.observeApplied(ctx)
	}
	c.logger.DebugContext(ctx, "labour plan: message handled", "outcome", outcome, "partition", msg.Partition, "offset", msg.Offset, "version", m.req.Version)
	return c.commit(ctx, msg)
}

func (c *LabourPlanConsumer) observe(ctx context.Context, outcome string) {
	if c.observer != nil {
		c.observer.MessageHandled(ctx, outcome)
	}
}

func (c *LabourPlanConsumer) observeApplied(ctx context.Context) {
	if c.observer != nil {
		c.observer.Applied(ctx, c.now())
	}
}

// applyWithRetry runs the apply until it succeeds, with a backoff that grows to a cap, for as long as ctx lives. It
// gives up at once, returning the error, only when no retry can help: the requirement breaks the contract or the
// store refused the data itself.
func (c *LabourPlanConsumer) applyWithRetry(ctx context.Context, m decodedPlan) (string, error) {
	wait := c.retryInitial
	for attempt := 1; ; attempt++ {
		outcome, err := c.apply.Execute(ctx, m.id, m.req)
		if err == nil {
			return outcome, nil
		}
		if isPermanentApply(err) || ctx.Err() != nil {
			return "", err
		}
		c.observe(ctx, usecases.OutcomeRetried)
		reason := strings.ReplaceAll(strings.ReplaceAll(BoundCause(errors.New(errdesc.Describe(err))), "\r", ""), "\n", "")
		c.logger.WarnContext(ctx, "labour plan: applying the message failed, retrying; the offset stays uncommitted",
			"attempt", attempt, "retry_in", wait, "error", reason)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
		wait = min(2*wait, c.retryMax)
	}
}

// isPermanentApply tells a failure that no retry can fix (the requirement breaks the contract, or the store refused
// the data itself) from one that is the environment's (connection, timeout, serialization, failover, anything else).
func isPermanentApply(err error) bool {
	return errors.Is(err, coverage.ErrInvalidRequirement) || errors.Is(err, ports.ErrStoreRejected)
}

// deadLetterLabourPlan records cause, writes the raw message (plus error headers) to the dead-letter topic, counts it
// as poison and commits past it. The reason that reaches the log is event-derived text, so its line breaks are
// stripped here, in this function, before the logger sees it.
func (c *LabourPlanConsumer) deadLetterLabourPlan(ctx context.Context, span trace.Span, msg segmentio.Message, cause error) error {
	reason := strings.ReplaceAll(strings.ReplaceAll(BoundCause(cause), "\r", ""), "\n", "")
	// The dead letter keeps the cause; the log and the span must not quote its values.
	shown := strings.ReplaceAll(strings.ReplaceAll(BoundCause(errors.New(errdesc.Describe(cause))), "\r", ""), "\n", "")
	span.RecordError(errors.New(shown))
	span.SetStatus(codes.Error, shown)
	c.logger.ErrorContext(ctx, "labour plan: sending message to the dead-letter topic",
		"dlq_topic", c.topic+LabourPlanDLQTopicSuffix, "offset", msg.Offset, "partition", msg.Partition, "reason", shown)
	dead := segmentio.Message{Key: msg.Key, Value: msg.Value, Headers: dlqHeaders(msg, reason, c.now())}
	sendCtx, end := producespan.Start(ctx, c.topic+LabourPlanDLQTopicSuffix, &dead)
	err := c.dlq.WriteMessages(sendCtx, dead)
	end(err)
	if err != nil {
		return fmt.Errorf("labour plan: publish to dead-letter topic: %w", err)
	}
	c.observe(ctx, usecases.OutcomePoison)
	return c.commit(ctx, msg)
}

// headerCarrier adapts a kafka-go header slice to OTel's propagation.TextMapCarrier so the producer's trace context
// can be read off a consumed message.
type headerCarrier struct {
	headers []segmentio.Header
}

func (c headerCarrier) Get(key string) string {
	for _, h := range c.headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

func (c headerCarrier) Set(string, string) {}

func (c headerCarrier) Keys() []string {
	keys := make([]string, 0, len(c.headers))
	for _, h := range c.headers {
		keys = append(keys, h.Key)
	}
	return keys
}

// startLabourPlanSpan continues the producer's trace from msg's headers in a "kafka.consume <topic>" consumer span.
func startLabourPlanSpan(ctx context.Context, msg segmentio.Message) (context.Context, trace.Span) {
	ctx = otel.GetTextMapPropagator().Extract(ctx, propagation.TextMapCarrier(headerCarrier{headers: msg.Headers}))
	return otel.Tracer(tracerName).Start(ctx, "kafka.consume "+msg.Topic,
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			semconv.MessagingSystemKafka,
			semconv.MessagingDestinationName(msg.Topic),
			semconv.MessagingOperationName("process"),
		),
	)
}

// commit commits the offset of msg. A rebalance that refuses it is not a failure: the message stays uncommitted, is redelivered, and
// the claim on its event id makes the second application a no-op.
func (c *LabourPlanConsumer) commit(ctx context.Context, msg segmentio.Message) error {
	err := c.current().CommitMessages(ctx, msg)
	if err != nil && rideOutRebalance(ctx, c.logger, c.topic, opCommit, err) {
		return nil
	}
	return err
}

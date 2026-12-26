// Package kafka is the outbound Kafka adapter: the writer the outbox relay publishes through. The
// message carries its own topic, so the writer has none (kafka-go refuses a topic on both).
package kafka

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	kafkago "github.com/segmentio/kafka-go"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/producespan"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
)

const (
	// writerBatchTimeout is how long the writer waits for a batch to fill. The relay sends one row per
	// call, so a batch never fills and the wait is paid per row: kafka-go's default of one second would cap the
	// relay at about one event a second, and the 10ms this was set to at about 60 (measured against a real
	// broker: 5001 events in 85 s, against 14 s at 1ms, which is what a publication of the largest roster is).
	writerBatchTimeout = time.Millisecond
	// writerMaxAttempts is the writer's own retry count of one call; the relay retries across passes.
	writerMaxAttempts = 2
	// SendTimeout bounds one send. kafka-go's dial, resolve and partition lookup carry no deadline of
	// their own, and one send that never returns would hold the claimed rows with no error surfaced.
	SendTimeout = 15 * time.Second
	// writerRequiredAcks makes every write wait for all in-sync replicas: the default, none, would let
	// the relay mark rows published that the broker never stored.
	writerRequiredAcks = kafkago.RequireAll
)

// ErrNoTopic is returned for a message that names no topic.
var ErrNoTopic = errors.New("kafka: message has no topic")

// Writer is the part of *kafkago.Writer the sink uses, so a test can put a fake in its place.
type Writer interface {
	WriteMessages(ctx context.Context, msgs ...kafkago.Message) error
	Close() error
}

// Sink writes outbox messages to Kafka, one call per message so a failure names the row that failed
// and the rows before it stay published.
type Sink struct {
	writer  Writer
	timeout time.Duration
}

// NewWriter builds the producer: acknowledged by all in-sync replicas, partitioned by the message
// key with kafka-go's hash balancer (the key is the shift id, so one shift's events stay in order on
// one partition), and synchronous so a failed write reaches the caller.
func NewWriter(brokers []string) *kafkago.Writer {
	return &kafkago.Writer{
		Addr:                   kafkago.TCP(brokers...),
		Balancer:               &kafkago.Hash{},
		RequiredAcks:           writerRequiredAcks,
		BatchTimeout:           writerBatchTimeout,
		MaxAttempts:            writerMaxAttempts,
		AllowAutoTopicCreation: true,
	}
}

// ParseBrokers splits a comma-separated list, dropping blanks. It returns nil for an empty list.
func ParseBrokers(raw string) []string {
	var out []string
	for _, b := range strings.Split(raw, ",") {
		if b = strings.TrimSpace(b); b != "" {
			out = append(out, b)
		}
	}
	return out
}

// NewSink returns a Sink over the brokers. It does not dial.
func NewSink(brokers []string) *Sink { return NewSinkWithWriter(NewWriter(brokers)) }

// NewSinkWithWriter returns a Sink over w, which must set no topic.
func NewSinkWithWriter(w Writer) *Sink { return &Sink{writer: w, timeout: SendTimeout} }

// Send publishes the message on its own topic with its headers, under the send deadline.
func (s *Sink) Send(ctx context.Context, m events.Message) error {
	if m.Topic == "" {
		return fmt.Errorf("%w: %w: %s", events.ErrUndeliverable, ErrNoTopic, m.EventType)
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	msg := kafkago.Message{Topic: m.Topic, Key: m.Key, Value: m.Value, Headers: events.KafkaHeaders(m.Headers)}
	ctx, end := producespan.Start(ctx, m.Topic, &msg)
	err := s.writer.WriteMessages(ctx, msg)
	end(err)
	if err != nil {
		if permanent(err) {
			return fmt.Errorf("%w: kafka: write %s to %s: %w", events.ErrUndeliverable, m.EventType, m.Topic, err)
		}
		return fmt.Errorf("kafka: write %s to %s: %w", m.EventType, m.Topic, err)
	}
	return nil
}

// refusals are the broker answers that concern the message itself, so a retry gets the same answer.
// Everything else (leader moves, timeouts, a broker that is away) is transient.
var refusals = []error{
	kafkago.MessageSizeTooLarge, kafkago.InvalidMessage, kafkago.InvalidMessageSize, kafkago.RecordListTooLarge,
}

// permanent reports whether err says the message itself is refused. A write error of the writer is
// one error or, for a batch, a list with one slot per message; the sink writes one message a call.
func permanent(err error) bool {
	var list kafkago.WriteErrors
	if errors.As(err, &list) {
		return slices.ContainsFunc(list, func(e error) bool { return e != nil && permanent(e) })
	}
	return slices.ContainsFunc(refusals, func(r error) bool { return errors.Is(err, r) })
}

// Close releases the writer.
func (s *Sink) Close() error { return s.writer.Close() }

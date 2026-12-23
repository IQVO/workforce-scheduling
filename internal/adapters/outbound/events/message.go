// Package events turns the domain events of the shift calendar, of the work profile and of the work rule policy into the messages the outbox stores
// and the relay publishes: CloudEvents 1.0 in structured mode, one message per event, built only
// through internal/adapters/kafka/cloudevents. It knows nothing about Postgres or the broker.
package events

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

// TopicEvents is the integration topic: the only topic this context publishes on.
const TopicEvents = "warehouse.workforce-scheduling.events"

// ErrUndeliverable marks a send error that no retry can cure: the broker refuses this very message
// (too large, malformed, no topic), so sending it again fails the same way. The relay parks such a
// row at once instead of retrying it up to the attempt cap while every other key waits.
var ErrUndeliverable = errors.New("events: the message can never be delivered as it is")

// Header is one Kafka header of a message.
type Header struct {
	Key   string
	Value string
}

// Message is one wire-ready Kafka message: everything the broker write needs except the
// connection. Key is the id of the aggregate (the scheduled shift id, the associate id, the site), so the events of
// one aggregate stay in order on one partition; EventID is the CloudEvents id minted once for the occurrence, stored with the row so a
// redelivery carries the same id.
type Message struct {
	Topic     string
	Key       []byte
	EventType string
	EventID   string
	Value     []byte
	Headers   []Header
}

// Trace and baggage-free header names the producer forwards untouched.
const (
	headerTraceparent = "traceparent"
	headerTracestate  = "tracestate"
)

// traceHeaders returns the W3C trace context carried by ctx at the moment of the call: the span
// of the request whose unit of work raised the event, so the consumer's span parents onto it and
// not onto the relay's.
func traceHeaders(ctx context.Context) []Header {
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	var out []Header
	for _, k := range []string{headerTraceparent, headerTracestate} {
		if v := carrier.Get(k); v != "" {
			out = append(out, Header{Key: k, Value: v})
		}
	}
	return out
}

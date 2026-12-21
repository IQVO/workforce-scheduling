package events

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	kafkago "github.com/segmentio/kafka-go"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// EntityShift is the entity segment of the `type` of every event of this package.
const EntityShift = "shift"

// SchemaVersion is the dataschema version of every payload. A breaking change to a payload is a
// new `.v2` type with its own encoder, never a change to a version-1 shape.
const SchemaVersion = 1

// ErrNoEncoder is returned for a domain event this package has no encoder for. A new domain event
// without an encoder fails the unit of work that raised it; the sensor in the tests fails earlier.
var ErrNoEncoder = errors.New("events: no encoder for the domain event")

// Encoder builds the outbox message of a domain event. The zero value mints ids with a random
// UUID; a test injects NewID.
type Encoder struct {
	// NewID mints the CloudEvents id of one occurrence. Nil means a random UUID (version 4).
	NewID func() string
}

// shape is what an event contributes to the envelope: its name, subject, time and payload.
type shape struct {
	name    string
	subject string
	at      time.Time
	data    any
}

// Encode builds the message of one domain event. The encoding is pure: the trace headers are the
// only thing it reads from ctx.
func (e Encoder) Encode(ctx context.Context, ev calendar.Event) (Message, error) {
	s, err := describe(ev)
	if err != nil {
		return Message{}, err
	}
	id := e.mint()
	value, err := cloudevents.New(cloudevents.Spec{
		ID: id, Entity: EntityShift, EventName: s.name, Subject: s.subject, Time: s.at,
		Stream: cloudevents.StreamEvents, Version: SchemaVersion, Data: s.data,
	})
	if err != nil {
		return Message{}, fmt.Errorf("events: encode %s: %w", s.name, err)
	}
	ct := cloudevents.ContentTypeHeader()
	headers := append([]Header{{Key: ct.Key, Value: string(ct.Value)}}, traceHeaders(ctx)...)
	return Message{
		Topic: TopicEvents, Key: []byte(s.subject), EventType: cloudevents.Type(EntityShift, s.name),
		EventID: id, Value: value, Headers: headers,
	}, nil
}

func (e Encoder) mint() string {
	if e.NewID != nil {
		return e.NewID()
	}
	return uuid.NewString()
}

// EncodeAll encodes the events in order. The first failure aborts: the caller fails its unit of
// work, so nothing is half written.
func (e Encoder) EncodeAll(ctx context.Context, evs ...calendar.Event) ([]Message, error) {
	out := make([]Message, 0, len(evs))
	for _, ev := range evs {
		m, err := e.Encode(ctx, ev)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// KafkaHeaders converts the headers of a message to kafka-go's.
func KafkaHeaders(hs []Header) []kafkago.Header {
	out := make([]kafkago.Header, len(hs))
	for i, h := range hs {
		out[i] = kafkago.Header{Key: h.Key, Value: []byte(h.Value)}
	}
	return out
}

// describe maps a domain event to its envelope facts and payload. The domain raises events by
// value only.
func describe(ev calendar.Event) (shape, error) {
	switch v := ev.(type) {
	case calendar.ShiftScheduled:
		return shape{name: v.EventName(), subject: v.ScheduledShiftId.String(), at: v.OccurredAt, data: scheduledData(v)}, nil
	case calendar.ShiftCancelled:
		return shape{name: v.EventName(), subject: v.ScheduledShiftId.String(), at: v.OccurredAt, data: cancelledData(v)}, nil
	}
	return shape{}, fmt.Errorf("%w: %T", ErrNoEncoder, ev)
}

// EncodedEventNames lists, sorted, the names of the domain events this package encodes. The
// sensor compares it with the events the domain declares and with the AsyncAPI messages.
func EncodedEventNames() []string {
	names := []string{calendar.ShiftScheduled{}.EventName(), calendar.ShiftCancelled{}.EventName()}
	sort.Strings(names)
	return names
}

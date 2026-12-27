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
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// The entity segment of the `type` of an event: the shift events say "shift", the qualification events,
// which belong to the work profile of one associate, say "associate", and the work rule event of a site
// says "workrulepolicy", those of a roster say "schedule" and those of the coverage of a roster say "coverage".
const (
	EntityShift          = "shift"
	EntityAssociate      = "associate"
	EntityWorkRulePolicy = "workrulepolicy"
	EntitySchedule       = "schedule"
)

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

// shape is what an event contributes to the envelope: its entity, name, subject, time and payload.
type shape struct {
	entity  string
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
		ID: id, Entity: s.entity, EventName: s.name, Subject: s.subject, Time: s.at,
		Stream: cloudevents.StreamEvents, Version: SchemaVersion, Data: s.data,
	})
	if err != nil {
		return Message{}, fmt.Errorf("events: encode %s: %w", s.name, err)
	}
	ct := cloudevents.ContentTypeHeader()
	headers := append([]Header{{Key: ct.Key, Value: string(ct.Value)}}, traceHeaders(ctx)...)
	return Message{
		Topic: TopicEvents, Key: []byte(s.subject), EventType: cloudevents.Type(s.entity, s.name),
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
		return shape{entity: EntityShift, name: v.EventName(), subject: v.ScheduledShiftId.String(), at: v.OccurredAt, data: scheduledData(v)}, nil
	case calendar.ShiftCancelled:
		return shape{entity: EntityShift, name: v.EventName(), subject: v.ScheduledShiftId.String(), at: v.OccurredAt, data: cancelledData(v)}, nil
	case profile.QualificationGranted:
		return shape{entity: EntityAssociate, name: v.EventName(), subject: v.AssociateId.String(), at: v.OccurredAt, data: grantedData(v)}, nil
	case profile.QualificationRevoked:
		return shape{entity: EntityAssociate, name: v.EventName(), subject: v.AssociateId.String(), at: v.OccurredAt, data: revokedData(v)}, nil
	case rules.WorkRulePolicyChanged:
		return shape{entity: EntityWorkRulePolicy, name: v.EventName(), subject: v.Site.String(), at: v.OccurredAt, data: workRulePolicyChanged(v)}, nil
	}
	return describeSchedule(ev)
}

// EncodedEventNames lists, sorted, the names of the domain events this package encodes. The
// sensor compares it with the events the domain declares and with the AsyncAPI messages.
func EncodedEventNames() []string {
	names := []string{
		calendar.ShiftScheduled{}.EventName(), calendar.ShiftCancelled{}.EventName(),
		profile.QualificationGranted{}.EventName(), profile.QualificationRevoked{}.EventName(),
		rules.WorkRulePolicyChanged{}.EventName(), schedule.SchedulePublished{}.EventName(),
		schedule.AssociateScheduled{}.EventName(), schedule.AssociateUnscheduled{}.EventName(), coverage.CoverageGapDetected{}.EventName(), coverage.CoverageEvaluated{}.EventName(), adherence.ScheduleAdherenceMissed{}.EventName(),
		timeoff.TimeOffApproved{}.EventName(), flex.FlexOfferOpened{}.EventName(), flex.FlexOfferAccepted{}.EventName(), flex.FlexOfferClosed{}.EventName(),
	}
	sort.Strings(names)
	return names
}

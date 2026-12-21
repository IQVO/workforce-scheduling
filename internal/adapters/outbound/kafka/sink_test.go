package kafka_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/kafka"
)

type fakeWriter struct {
	got      []kafkago.Message
	deadline time.Duration
	err      error
	closed   bool
}

func (f *fakeWriter) WriteMessages(ctx context.Context, msgs ...kafkago.Message) error {
	if d, ok := ctx.Deadline(); ok {
		f.deadline = time.Until(d)
	}
	f.got = append(f.got, msgs...)
	return f.err
}

func (f *fakeWriter) Close() error { f.closed = true; return nil }

var sample = events.Message{
	Topic: "t", Key: []byte("k"), EventType: "x.Y", Value: []byte("{}"),
	Headers: []events.Header{{Key: "content-type", Value: "c"}, {Key: "traceparent", Value: "tp"}},
}

func TestSendWritesOneMessageOnItsOwnTopic(t *testing.T) {
	w := &fakeWriter{}
	if err := kafka.NewSinkWithWriter(w).Send(context.Background(), sample); err != nil {
		t.Fatal(err)
	}
	want := []kafkago.Message{{Topic: "t", Key: []byte("k"), Value: []byte("{}"), Headers: []kafkago.Header{
		{Key: "content-type", Value: []byte("c")}, {Key: "traceparent", Value: []byte("tp")},
	}}}
	if !reflect.DeepEqual(w.got, want) {
		t.Fatalf("written = %+v, want %+v", w.got, want)
	}
}

func TestSendRunsUnderTheSendDeadline(t *testing.T) {
	w := &fakeWriter{}
	if err := kafka.NewSinkWithWriter(w).Send(context.Background(), sample); err != nil {
		t.Fatal(err)
	}
	if w.deadline <= 0 || w.deadline > kafka.SendTimeout {
		t.Fatalf("deadline = %v, want within (0, %v]", w.deadline, kafka.SendTimeout)
	}
	if kafka.SendTimeout != 15*time.Second {
		t.Fatalf("SendTimeout = %v, the fleet bound is 15s", kafka.SendTimeout)
	}
}

func TestSendRefusesAMessageWithoutATopic(t *testing.T) {
	w := &fakeWriter{}
	m := sample
	m.Topic = ""
	if err := kafka.NewSinkWithWriter(w).Send(context.Background(), m); !errors.Is(err, kafka.ErrNoTopic) {
		t.Fatalf("Send = %v, want ErrNoTopic", err)
	}
	if len(w.got) != 0 {
		t.Fatalf("a topic-less message reached the writer: %+v", w.got)
	}
}

func TestSendReportsTheFailureOfTheWriter(t *testing.T) {
	boom := errors.New("broker down")
	err := kafka.NewSinkWithWriter(&fakeWriter{err: boom}).Send(context.Background(), sample)
	if !errors.Is(err, boom) {
		t.Fatalf("Send = %v, want the writer's error", err)
	}
}

func TestCloseClosesTheWriter(t *testing.T) {
	w := &fakeWriter{}
	if err := kafka.NewSinkWithWriter(w).Close(); err != nil || !w.closed {
		t.Fatalf("Close = %v closed=%v", err, w.closed)
	}
}

func TestTheProducerIsAcknowledgedByAllHashedAndTopicFree(t *testing.T) {
	w := kafka.NewWriter([]string{"a:9092", "b:9092"})
	if w.RequiredAcks != kafkago.RequireAll {
		t.Fatalf("RequiredAcks = %v, want all", w.RequiredAcks)
	}
	if _, ok := w.Balancer.(*kafkago.Hash); !ok {
		t.Fatalf("Balancer = %T, want the hash of the key", w.Balancer)
	}
	if w.Topic != "" || w.Async || w.BatchTimeout != 10*time.Millisecond || w.MaxAttempts != 2 {
		t.Fatalf("topic %q async %v batch timeout %v attempts %d", w.Topic, w.Async, w.BatchTimeout, w.MaxAttempts)
	}
	if w.Addr.String() != "a:9092,b:9092" {
		t.Fatalf("Addr = %v", w.Addr)
	}
}

func TestParseBrokers(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil}, {" , ", nil}, {"a:9092", []string{"a:9092"}}, {" a:1 , b:2 ,", []string{"a:1", "b:2"}},
	}
	for _, c := range cases {
		if got := kafka.ParseBrokers(c.in); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("ParseBrokers(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

// A refusal that concerns the message itself is undeliverable (no retry cures it); everything else,
// a leader move, a timeout, a plain failure, stays transient. The writer reports a batch as a list
// with one slot per message, and the oversize check of the client as its own type.
func TestOnlyTheRefusalsOfTheMessageAreUndeliverable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"broker: message size too large", kafkago.MessageSizeTooLarge, true},
		{"client: message too large", kafkago.MessageTooLargeError{}, true},
		{"broker: invalid message", kafkago.InvalidMessage, true},
		{"broker: invalid message size", kafkago.InvalidMessageSize, true},
		{"broker: record list too large", kafkago.RecordListTooLarge, true},
		{"refusal inside a batch list", kafkago.WriteErrors{nil, kafkago.MessageSizeTooLarge}, true},
		{"refusal wrapped", fmt.Errorf("wrapped: %w", kafkago.InvalidMessage), true},
		{"leader not available", kafkago.LeaderNotAvailable, false},
		{"request timed out", kafkago.RequestTimedOut, false},
		{"transient inside a batch list", kafkago.WriteErrors{nil, kafkago.LeaderNotAvailable}, false},
		{"deadline", context.DeadlineExceeded, false},
		{"plain failure", errors.New("broker down"), false},
	}
	for _, c := range cases {
		err := kafka.NewSinkWithWriter(&fakeWriter{err: c.err}).Send(context.Background(), sample)
		if got := errors.Is(err, events.ErrUndeliverable); got != c.want {
			t.Errorf("%s: undeliverable = %v, want %v (error %v)", c.name, got, c.want, err)
		}
		if !errors.Is(err, c.err) && !errors.As(err, new(kafkago.WriteErrors)) && !errors.As(err, new(kafkago.MessageTooLargeError)) {
			t.Errorf("%s: the cause is lost from %v", c.name, err)
		}
	}
}

// A message without a topic can never be sent: undeliverable too.
func TestAMessageWithoutATopicIsUndeliverable(t *testing.T) {
	m := sample
	m.Topic = ""
	err := kafka.NewSinkWithWriter(&fakeWriter{}).Send(context.Background(), m)
	if !errors.Is(err, events.ErrUndeliverable) || !errors.Is(err, kafka.ErrNoTopic) {
		t.Fatalf("Send = %v, want both ErrUndeliverable and ErrNoTopic", err)
	}
}

package kafka_test

import (
	"context"
	"errors"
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

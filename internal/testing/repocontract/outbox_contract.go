package repocontract

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// RunOutboxContract runs the contract of the event sink as the outbox: what a committed message
// holds, that every message of a unit commits or none does, and that an event that cannot be
// encoded fails the unit of work.
func RunOutboxContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"outbox-message-is-a-keyed-cloudevent":               outboxMessageShape,
		"outbox-ids-are-minted-per-occurrence":               outboxIdsDiffer,
		"outbox-encode-failure-fails-the-unit":               outboxEncodeFailure,
		"outbox-rolled-back-unit-leaves-no-message":          outboxRollbackLeavesNothing,
		"outbox-panicking-unit-leaves-no-message":            outboxPanicLeavesNothing,
		"outbox-messages-follow-the-order-of-events":         outboxOrder,
		"outbox-append-nothing-writes-no-message":            outboxAppendNothing,
		"outbox-batch-commits-or-rolls-back-together":        outboxBatchAtomic,
		"outbox-profile-messages-are-keyed-by-the-associate": outboxProfileMessages,
		"outbox-profile-rolled-back-unit-leaves-no-message":  outboxProfileRollbackLeavesNothing,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

// strangeEvent is a domain event the encoder has no encoding for.
type strangeEvent struct{}

func (strangeEvent) EventName() string { return "Strange" }

func commitScenario(t *testing.T, e Env) *calendar.ScheduledShift {
	t.Helper()
	p, s := scenario(t)
	must(t, e.UoW.Do(context.Background(), func(ctx context.Context) error { return saveWithEvents(ctx, t, e, p, s) }))
	return s
}

// The message of a committed event is a CloudEvents 1.0 envelope on the integration topic whose
// key and subject are the shift id, with the type of the catalogue and a trace-free content type.
func outboxMessageShape(t *testing.T, e Env) {
	s := commitScenario(t, e)
	msgs := e.Messages(t)
	if len(msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msgs))
	}
	m := msgs[0]
	if m.Topic != events.TopicEvents || string(m.Key) != s.Id().String() {
		t.Fatalf("topic %q key %q, want %q and the shift id", m.Topic, m.Key, events.TopicEvents)
	}
	if m.EventType != "com.warehouse.wms.workforce-scheduling.shift.ShiftScheduled" {
		t.Fatalf("type = %q", m.EventType)
	}
	ev, err := cloudevents.Decode(m.Value)
	if err != nil {
		t.Fatalf("the stored value is not a CloudEvent: %v", err)
	}
	if ev.ID() != m.EventID || ev.Subject() != s.Id().String() || ev.Type() != m.EventType {
		t.Fatalf("envelope id %q subject %q type %q, row id %q", ev.ID(), ev.Subject(), ev.Type(), m.EventID)
	}
	var data struct {
		ScheduledShiftID string `json:"scheduled_shift_id"`
		Version          int64  `json:"version"`
	}
	if err := json.Unmarshal(ev.Data(), &data); err != nil || data.ScheduledShiftID != s.Id().String() || data.Version != 1 {
		t.Fatalf("data = %s (%v)", ev.Data(), err)
	}
	if len(m.Headers) == 0 || m.Headers[0].Key != "content-type" {
		t.Fatalf("headers = %+v, want the content type first", m.Headers)
	}
}

// Two occurrences never share an id, and the id of the stored row is the id inside the envelope.
func outboxIdsDiffer(t *testing.T, e Env) {
	_, a := scenario(t)
	must(t, a.Cancel(created, "SITE_CLOSED"))
	p, _ := scenario(t)
	b := fromPattern(t, 2, p, "2026-12-22")
	must(t, e.UoW.Do(context.Background(), func(ctx context.Context) error {
		must(t, e.Patterns.Save(ctx, p, 0))
		must(t, e.Shifts.Save(ctx, a, 0))
		must(t, e.Events.Append(ctx, a.PullEvents()...))
		must(t, e.Shifts.Save(ctx, b, 0))
		return e.Events.Append(ctx, b.PullEvents()...)
	}))
	seen := map[string]bool{}
	for _, m := range e.Messages(t) {
		if m.EventID == "" || seen[m.EventID] {
			t.Fatalf("event id %q is empty or repeated among %d messages", m.EventID, len(e.Messages(t)))
		}
		seen[m.EventID] = true
	}
	if len(seen) != 3 {
		t.Fatalf("messages = %d, want 3 (scheduled, cancelled, scheduled)", len(seen))
	}
}

// An event with no encoding fails the unit of work and takes its rows down with it.
func outboxEncodeFailure(t *testing.T, e Env) {
	p, s := scenario(t)
	err := e.UoW.Do(context.Background(), func(ctx context.Context) error {
		must(t, saveWithEvents(ctx, t, e, p, s))
		return e.Events.Append(ctx, strangeEvent{})
	})
	if !errors.Is(err, events.ErrNoEncoder) {
		t.Fatalf("Do = %v, want ErrNoEncoder", err)
	}
	assertNothingKept(t, e, p, s)
	if got := e.Messages(t); len(got) != 0 {
		t.Fatalf("messages after a failed encoding = %d", len(got))
	}
}

// A unit of work that fails after appending leaves no message.
func outboxRollbackLeavesNothing(t *testing.T, e Env) {
	p, s := scenario(t)
	_ = e.UoW.Do(context.Background(), func(ctx context.Context) error {
		must(t, saveWithEvents(ctx, t, e, p, s))
		return errors.New("boom")
	})
	if got := e.Messages(t); len(got) != 0 {
		t.Fatalf("messages after a rollback = %d", len(got))
	}
}

// A unit of work that panics after appending leaves no message either, and the panic still reaches
// the caller: the twin and Postgres are held to the same rollback on a panic as on an error.
func outboxPanicLeavesNothing(t *testing.T, e Env) {
	p, s := scenario(t)
	func() {
		defer func() {
			if r := recover(); r != "boom" {
				t.Fatalf("recovered %v, want the panic of the function to reach the caller", r)
			}
		}()
		_ = e.UoW.Do(context.Background(), func(ctx context.Context) error {
			must(t, saveWithEvents(ctx, t, e, p, s))
			panic("boom")
		})
	}()
	if got := e.Messages(t); len(got) != 0 {
		t.Fatalf("messages after a panic = %d, want none", len(got))
	}
	assertNothingKept(t, e, p, s)
}

// The messages of one unit follow the order the events were appended in; the cancel of a shift
// comes after its schedule.
func outboxOrder(t *testing.T, e Env) {
	p, s := scenario(t)
	must(t, s.Cancel(created, "SITE_CLOSED"))
	must(t, e.UoW.Do(context.Background(), func(ctx context.Context) error {
		must(t, e.Patterns.Save(ctx, p, 0))
		must(t, e.Shifts.Save(ctx, s, 0))
		return e.Events.Append(ctx, s.PullEvents()...)
	}))
	var got []string
	for _, m := range e.Messages(t) {
		got = append(got, m.EventType)
	}
	want := []string{
		"com.warehouse.wms.workforce-scheduling.shift.ShiftScheduled",
		"com.warehouse.wms.workforce-scheduling.shift.ShiftCancelled",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("types = %v, want %v", got, want)
	}
}

func outboxAppendNothing(t *testing.T, e Env) {
	must(t, e.Events.Append(context.Background()))
	if got := e.Messages(t); len(got) != 0 {
		t.Fatalf("messages = %d", len(got))
	}
}

// Appended outside a unit of work, a batch is written whole or not at all: one event of the batch
// that cannot be encoded writes none of the others.
func outboxBatchAtomic(t *testing.T, e Env) {
	_, s := scenario(t)
	good := s.PullEvents()
	err := e.Events.Append(context.Background(), append(good, strangeEvent{})...)
	if !errors.Is(err, events.ErrNoEncoder) {
		t.Fatalf("Append = %v, want ErrNoEncoder", err)
	}
	if got := e.Messages(t); len(got) != 0 {
		t.Fatalf("a refused batch wrote %d message(s)", len(got))
	}
	must(t, e.Events.Append(context.Background(), good...))
	if got := e.Messages(t); len(got) != 1 {
		t.Fatalf("messages = %d, want 1", len(got))
	}
}

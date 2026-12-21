//go:build integration

package postgres_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	outboundkafka "github.com/claudioed/workforce-scheduling/internal/adapters/outbound/kafka"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
)

// errRefused is a send error the broker will give for ever for the same message.
var errRefused = fmt.Errorf("%w: message size too large", events.ErrUndeliverable)

func refuseTag(tag string) func(string) error {
	return func(got string) error {
		if got == tag {
			return errRefused
		}
		return nil
	}
}

// A row the broker refuses for good is parked by the pass that met it, with the error on it, and the
// other keys of the same pass are published: they do not wait for the cap to be reached by retries.
func TestARefusedRowIsParkedAtOnceAndTheOtherKeysGoOn(t *testing.T) {
	pool := newLeakSafePool(t)
	insertRow(t, pool, "poison", "bad")
	for i := 1; i <= 3; i++ {
		insertRow(t, pool, tagN("k", i), tagN("ok", i))
	}
	var logs bytes.Buffer
	obs := &countingObserver{}
	sink := &scriptedSink{fail: refuseTag("bad")}
	relay := postgres.NewOutboxRelay(pool, sink, slog.New(slog.NewTextHandler(&logs, nil)), postgres.WithMaxAttempts(20), postgres.WithObserver(obs))
	n, err := relay.RelayOnce(context.Background())
	if err != nil || n != 3 {
		t.Fatalf("RelayOnce = %d, %v, want the 3 healthy rows published and no error", n, err)
	}
	bad := readRow(t, pool, "bad")
	if bad.Published || bad.Attempts != 20 || !strings.Contains(bad.LastError, "message size too large") {
		t.Fatalf("the refused row = %+v, want unpublished, put at the cap of 20 with the error on it", bad)
	}
	if got := strings.Count(logs.String(), "level=ERROR"); got != 1 || !strings.Contains(logs.String(), "undeliverable") || !strings.Contains(logs.String(), "outbox_id=") {
		t.Fatalf("the park was logged %d times at ERROR, want once with the row's id: %s", got, logs.String())
	}
	if obs.published.Load() != 3 || obs.failed.Load() != 1 {
		t.Fatalf("observer: published %d failed %d, want 3 and 1", obs.published.Load(), obs.failed.Load())
	}
	if n, err := relay.RelayOnce(context.Background()); err != nil || n != 0 || len(sink.tags()) != 3 {
		t.Fatalf("a second pass = %d, %v, sent %v: the parked row is not claimed again", n, err, sink.tags())
	}
}

// A parked row releases its key: the later row of the same key is published by the next pass (the
// overtaking ADR 0009 accepts), and a row that already failed before keeps counting from there.
func TestAParkedRowReleasesTheLaterRowsOfItsKey(t *testing.T) {
	pool := newLeakSafePool(t)
	insertRow(t, pool, "shift-1", "bad")
	insertRow(t, pool, "shift-1", "later")
	if _, err := pool.Exec(context.Background(), `UPDATE outbox_events SET attempts = 25 WHERE event_id = 'bad'`); err != nil {
		t.Fatal(err)
	}
	relay := newRelay(pool, &scriptedSink{fail: refuseTag("bad")}, postgres.WithMaxAttempts(30))
	if n, err := relay.RelayOnce(context.Background()); err != nil || n != 0 {
		t.Fatalf("first pass = %d, %v", n, err)
	}
	if bad := readRow(t, pool, "bad"); bad.Attempts != 30 {
		t.Fatalf("attempts of the refused row = %d, want the cap of 30", bad.Attempts)
	}
	if n, err := relay.RelayOnce(context.Background()); err != nil || n != 1 || !readRow(t, pool, "later").Published {
		t.Fatalf("second pass = %d, %v: the later row of the key must go ahead once the refused one is parked", n, err)
	}
}

// A transient failure is not a refusal: it still stops the pass at the first failed row, so a broker that
// is away costs one send deadline, not one per row.
func TestATransientFailureStillStopsThePass(t *testing.T) {
	pool := newLeakSafePool(t)
	insertRow(t, pool, "a", "first")
	insertRow(t, pool, "b", "second")
	sink := &scriptedSink{fail: func(tag string) error {
		if tag == "first" {
			return errBroker
		}
		return nil
	}}
	if n, err := newRelay(pool, sink, postgres.WithMaxAttempts(20)).RelayOnce(context.Background()); !errors.Is(err, errBroker) || n != 0 || len(sink.tags()) != 0 {
		t.Fatalf("RelayOnce = %d, %v, sent %v, want the pass stopped at the first failure", n, err, sink.tags())
	}
}

// With the cap off a refusal is retried like any other failure: parking needs a cap to park at.
func TestWithNoCapARefusalStillStopsThePass(t *testing.T) {
	pool := newLeakSafePool(t)
	insertRow(t, pool, "a", "bad")
	insertRow(t, pool, "b", "ok")
	sink := &scriptedSink{fail: refuseTag("bad")}
	n, err := newRelay(pool, sink, postgres.WithMaxAttempts(0)).RelayOnce(context.Background())
	if !errors.Is(err, events.ErrUndeliverable) || n != 0 || len(sink.tags()) != 0 {
		t.Fatalf("RelayOnce = %d, %v, sent %v", n, err, sink.tags())
	}
	if bad := readRow(t, pool, "bad"); bad.Attempts != 1 || bad.Published {
		t.Fatalf("refused row = %+v, want one attempt recorded and still claimable", bad)
	}
}

// insertValueRow writes an outbox row with the value given.
func insertValueRow(t *testing.T, pool *pgxpool.Pool, topic, key, tag string, value []byte) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO outbox_events (event_id, topic, event_type, key, value) VALUES ($1, $2, 'x.y.Z', $3, $4)`,
		tag, topic, []byte(key), value); err != nil {
		t.Fatal(err)
	}
}

// The same against a real broker: a 2 MiB value is refused by the writer and the broker alike for ever. It is
// parked by the first pass, the healthy rows of other keys are published in that same pass, and the later
// row of its key follows in the next; the time is a pass, not the retries of the cap with their backoff.
func TestARowTheBrokerRefusesForeverDoesNotStallTheOtherKeys(t *testing.T) {
	pool := newLeakSafePool(t)
	topic := kafkatest.Topic(t, "refused")
	insertValueRow(t, pool, topic, "poison-key", "poison", bytes.Repeat([]byte("x"), 2<<20))
	for i := 1; i <= 5; i++ {
		insertValueRow(t, pool, topic, tagN("other-", i), tagN("ok", i), []byte(`{"id":"x"}`))
	}
	insertValueRow(t, pool, topic, "poison-key", "later", []byte(`{"id":"later"}`))
	relay := postgres.NewOutboxRelay(pool, outboundkafka.NewSink(kafkatest.Brokers(t)), nil, postgres.WithMaxAttempts(3))
	start := time.Now()
	n, err := relay.RelayOnce(context.Background())
	if err != nil || n != 5 {
		t.Fatalf("first pass = %d, %v, want the 5 healthy rows and no error", n, err)
	}
	if poison := readRow(t, pool, "poison"); poison.Published || poison.Attempts != 3 || !strings.Contains(strings.ToLower(poison.LastError), "too large") {
		t.Fatalf("poison row = %+v, want parked at the cap of 3 with the broker's reason", poison)
	}
	if n, err := relay.RelayOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("second pass = %d, %v, want the later row of the poison key", n, err)
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Fatalf("the two passes took %v", took)
	}
	if got := kafkatest.ReadN(t, topic, 6, 30*time.Second); len(got) != 6 {
		t.Fatalf("topic holds %d messages, want 6", len(got))
	}
}

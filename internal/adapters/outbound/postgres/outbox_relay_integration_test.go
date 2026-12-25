//go:build integration

package postgres_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
)

func TestRelayPublishesInIdOrderAndMarksTheRowsPublished(t *testing.T) {
	pool := newLeakSafePool(t)
	// ids are not in key order, so a relay that orders by anything but the id shows here
	for _, tag := range []string{"e", "d", "c", "b", "a"} {
		insertRow(t, pool, "key-"+tag, tag)
	}
	sink, obs := &scriptedSink{}, &countingObserver{}
	n, err := newRelay(pool, sink, postgres.WithObserver(obs)).RelayOnce(context.Background())
	if err != nil || n != 5 {
		t.Fatalf("RelayOnce = %d, %v", n, err)
	}
	if got := sink.tags(); !reflect.DeepEqual(got, []string{"e", "d", "c", "b", "a"}) {
		t.Fatalf("sent %v, want the order the rows were written in", got)
	}
	for _, tag := range []string{"a", "b", "c", "d", "e"} {
		if got := readRow(t, pool, tag); !got.Published || got.Attempts != 1 || got.LastError != "" {
			t.Fatalf("row %s = %+v", tag, got)
		}
	}
	if obs.published.Load() != 5 || obs.failed.Load() != 0 {
		t.Fatalf("observer: published %d failed %d", obs.published.Load(), obs.failed.Load())
	}
	if n, err := newRelay(pool, sink).RelayOnce(context.Background()); err != nil || n != 0 || len(sink.tags()) != 5 {
		t.Fatalf("a second pass = %d, %v, sent %d: nothing is published twice", n, err, len(sink.tags()))
	}
}

func TestRelayClaimsAtMostTheBatchSizeOldestFirst(t *testing.T) {
	pool := newLeakSafePool(t)
	for i := 1; i <= 5; i++ {
		insertRow(t, pool, tagN("k", i), tagN("r", i))
	}
	sink := &scriptedSink{}
	n, err := newRelay(pool, sink, postgres.WithBatchSize(3)).RelayOnce(context.Background())
	if err != nil || n != 3 || !reflect.DeepEqual(sink.tags(), []string{"r1", "r2", "r3"}) {
		t.Fatalf("pass = %d, %v, sent %v: want the three oldest", n, err, sink.tags())
	}
}

// A failed send marks nothing published, records the error on its row, keeps the rows sent before it and
// leaves the rows after it alone.
func TestRelayNeverMarksAFailedSendPublished(t *testing.T) {
	pool := newLeakSafePool(t)
	for _, tag := range []string{"a", "b", "c"} {
		insertRow(t, pool, "key-"+tag, tag)
	}
	obs := &countingObserver{}
	sink := &scriptedSink{fail: func(tag string) error {
		if tag == "b" {
			return errBroker
		}
		return nil
	}}
	n, err := newRelay(pool, sink, postgres.WithObserver(obs)).RelayOnce(context.Background())
	if !errors.Is(err, errBroker) || n != 1 {
		t.Fatalf("RelayOnce = %d, %v, want 1 published and the broker error", n, err)
	}
	if a, b, c := readRow(t, pool, "a"), readRow(t, pool, "b"), readRow(t, pool, "c"); !a.Published ||
		b.Published || b.Attempts != 1 || !strings.Contains(b.LastError, "broker down") ||
		c.Published || c.Attempts != 0 {
		t.Fatalf("rows a=%+v b=%+v c=%+v", a, b, c)
	}
	if obs.published.Load() != 1 || obs.failed.Load() != 1 {
		t.Fatalf("observer: published %d failed %d", obs.published.Load(), obs.failed.Load())
	}
}

// The events of one key are published in the order they were written, even while an earlier one of the
// key is failing: a later one is never claimed ahead of it.
func TestRelayKeepsTheOrderOfOneKey(t *testing.T) {
	pool := newLeakSafePool(t)
	insertRow(t, pool, "shift-1", "a1")
	insertRow(t, pool, "shift-1", "a2")
	insertRow(t, pool, "shift-2", "b1")
	failing := true
	sink := &scriptedSink{fail: func(tag string) error {
		if failing && tag == "a1" {
			return errBroker
		}
		return nil
	}}
	relay := newRelay(pool, sink)
	if _, err := relay.RelayOnce(context.Background()); !errors.Is(err, errBroker) {
		t.Fatalf("first pass = %v", err)
	}
	failing = false
	for i := 0; i < 3; i++ {
		if _, err := relay.RelayOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	got := sink.tags()
	if !reflect.DeepEqual(got, []string{"a1", "b1", "a2"}) {
		t.Fatalf("sent %v: a2 must follow a1, and a pass publishes one row of a key", got)
	}
}

// After maxAttempts failed sends a row is no longer claimed, is reported once at ERROR with its
// coordinates and keeps its error; the later rows of its key go ahead.
func TestRelayParksARowThatReachedTheAttemptCap(t *testing.T) {
	pool := newLeakSafePool(t)
	insertRow(t, pool, "shift-1", "poison")
	insertRow(t, pool, "shift-1", "later")
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	sink := &scriptedSink{fail: func(tag string) error {
		if tag == "poison" {
			return errBroker
		}
		return nil
	}}
	relay := postgres.NewOutboxRelay(pool, sink, logger, postgres.WithMaxAttempts(2))
	for i := 0; i < 2; i++ {
		if _, err := relay.RelayOnce(context.Background()); !errors.Is(err, errBroker) {
			t.Fatalf("pass %d = %v", i, err)
		}
	}
	if got := strings.Count(logs.String(), "attempt cap"); got != 1 {
		t.Fatalf("the cap was logged %d times, want once: %s", got, logs.String())
	}
	// changed because: the key is the event subject, which can be an associate id; it is no longer logged.
	if strings.Contains(logs.String(), "shift-1") {
		t.Fatalf("the cap log carries the key: %s", logs.String())
	}
	for _, want := range []string{"level=ERROR", "outbox_id=", "topic=topic", "event_type=x.y.poison", "attempts=2"} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("the cap log lacks %q: %s", want, logs.String())
		}
	}
	if n, err := relay.RelayOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("third pass = %d, %v: the later row of the key must go ahead of the parked one", n, err)
	}
	if p, l := readRow(t, pool, "poison"), readRow(t, pool, "later"); p.Published || p.Attempts != 2 || p.LastError == "" || !l.Published {
		t.Fatalf("poison = %+v later = %+v", p, l)
	}
}

// Run retries a failing broker with backoff, loses nothing and never publishes a row before its send
// succeeded.
func TestRunRetriesUntilTheBrokerAnswers(t *testing.T) {
	pool := newLeakSafePool(t)
	for i := 1; i <= 3; i++ {
		insertRow(t, pool, tagN("k", i), tagN("r", i))
	}
	var calls int
	sink := &scriptedSink{fail: func(string) error {
		calls++
		if calls <= 2 {
			return errBroker
		}
		return nil
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- newRelay(pool, sink, postgres.WithInterval(5*time.Millisecond)).Run(ctx) }()
	eventually(t, "all three rows published", func() bool { return readRow(t, pool, "r3").Published })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}
	if got := sink.tags(); !reflect.DeepEqual(got, []string{"r1", "r2", "r3"}) {
		t.Fatalf("sent %v, want each row once in order", got)
	}
	if r := readRow(t, pool, "r1"); r.Attempts != 3 || r.LastError != "" {
		t.Fatalf("r1 = %+v: two failures and one success, the error cleared", r)
	}
}

// Run reports every finished pass, the empty first one at boot and the failed ones included, so a caller can wait
// for the loop instead of sleeping.
func TestRunReportsEveryFinishedPass(t *testing.T) {
	pool := newLeakSafePool(t)
	insertRow(t, pool, "k", "r1")
	obs := &countingObserver{}
	sink := &scriptedSink{fail: func(string) error { return errBroker }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- newRelay(pool, sink, postgres.WithInterval(5*time.Millisecond), postgres.WithObserver(obs)).Run(ctx)
	}()
	eventually(t, "three finished passes", func() bool { return obs.passes.Load() >= 3 })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}
	if obs.published.Load() != 0 || obs.failed.Load() < 1 {
		t.Fatalf("published %d failed %d: the passes counted are the failing ones too", obs.published.Load(), obs.failed.Load())
	}
}

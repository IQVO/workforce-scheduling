//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
)

// waitFor fails the test when ch is not closed within ten seconds, instead of hanging until the test
// binary times out.
func waitFor(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// Two relays running at once claim disjoint rows (FOR UPDATE SKIP LOCKED), and the second never
// publishes the later event of a key whose earlier event the first holds.
func TestTwoRelaysClaimDisjointRowsAndKeepTheOrderOfAKey(t *testing.T) {
	pool := newLeakSafePool(t)
	insertRow(t, pool, "S", "s1")
	insertRow(t, pool, "R1", "r1")
	insertRow(t, pool, "R2", "r2")
	insertRow(t, pool, "S", "s2")
	insertRow(t, pool, "R3", "r3")

	held, release := make(chan struct{}), make(chan struct{})
	first := &scriptedSink{onSend: func(tag string) {
		if tag == "s1" {
			close(held)
			<-release
		}
	}}
	firstDone := make(chan error, 1)
	go func() {
		_, err := newRelay(pool, first, postgres.WithBatchSize(2)).RelayOnce(context.Background())
		firstDone <- err
	}()
	waitFor(t, held, "the first relay to start sending s1")

	second := &scriptedSink{}
	n, err := newRelay(pool, second).RelayOnce(context.Background())
	if err != nil || n != 2 || !reflect.DeepEqual(second.tags(), []string{"r2", "r3"}) {
		t.Fatalf("the second relay = %d, %v, sent %v: want r2 and r3 only (s1 and r1 are held, s2 follows s1)", n, err, second.tags())
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if n, err := newRelay(pool, second).RelayOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("the pass after the release = %d, %v, want s2", n, err)
	}
	all := append(first.tags(), second.tags()...)
	slices.Sort(all)
	if !reflect.DeepEqual(all, []string{"r1", "r2", "r3", "s1", "s2"}) {
		t.Fatalf("published %v: every row exactly once", all)
	}
	if !slices.Contains(second.tags(), "s2") || slices.Index(first.tags(), "s1") < 0 {
		t.Fatalf("first %v second %v", first.tags(), second.tags())
	}
}

// Cancelling the relay stops the claiming but never abandons a send in flight: the row whose send began
// is marked published before Run returns, and the rows after it stay for the next pass.
func TestCancellingTheRelayFinishesTheSendInFlight(t *testing.T) {
	pool := newLeakSafePool(t)
	for i := 1; i <= 3; i++ {
		insertRow(t, pool, tagN("k", i), tagN("g", i))
	}
	entered, release := make(chan struct{}), make(chan struct{})
	sink := &scriptedSink{onSend: func(tag string) {
		if tag == "g1" {
			close(entered)
			<-release
		}
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- newRelay(pool, sink, postgres.WithInterval(time.Hour)).Run(ctx) }()
	waitFor(t, entered, "the relay to start sending g1")
	cancel()
	select {
	case err := <-done:
		t.Fatalf("Run returned (%v) while a send was in flight", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}
	if g1, g2, g3 := readRow(t, pool, "g1"), readRow(t, pool, "g2"), readRow(t, pool, "g3"); !g1.Published || g2.Published || g3.Published {
		t.Fatalf("g1 %+v g2 %+v g3 %+v: only the row in flight is published", g1, g2, g3)
	}
	if n, err := newRelay(pool, &scriptedSink{}).RelayOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("the next pass = %d, %v, want the two rows left", n, err)
	}
}

// A relay with nothing to do waits for its interval or its cancellation, not a busy loop.
func TestAnIdleRelayStopsWhenCancelled(t *testing.T) {
	pool := newLeakSafePool(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- newRelay(pool, &scriptedSink{}, postgres.WithInterval(time.Hour)).Run(ctx) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an idle relay did not stop on cancel")
	}
}

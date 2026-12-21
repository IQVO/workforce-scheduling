package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/housekeeping"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
)

func TestTheHTTPServerBoundsTheTimeAndTheSizeOfWhatItReads(t *testing.T) {
	s := newHTTPServer(http.NotFoundHandler())
	if s.ReadHeaderTimeout != 5*time.Second || s.ReadTimeout != 30*time.Second || s.IdleTimeout != 120*time.Second || s.MaxHeaderBytes != 64<<10 {
		t.Fatalf("limits = header %v, read %v, idle %v, header bytes %d", s.ReadHeaderTimeout, s.ReadTimeout, s.IdleTimeout, s.MaxHeaderBytes)
	}
}

// The loops that use the pool stop, in the order given, before the pool closes.
func TestTheBackgroundLoopsStopBeforeThePoolCloses(t *testing.T) {
	var order []string
	note := func(s string) func() { return func() { order = append(order, s) } }
	stopBackgroundThenClosePool([]func(){note("relay stopped"), note("producer closed"), note("purger stopped")}, note("pool closed"))
	if strings.Join(order, ",") != "relay stopped,producer closed,purger stopped,pool closed" {
		t.Fatalf("order = %v", order)
	}
}

// The shutdown stops the relay first, closes the producer it used, then ends the purges.
func TestTheShutdownOrderIsRelayProducerPurges(t *testing.T) {
	var order []string
	note := func(s string) func() { return func() { order = append(order, s) } }
	for _, stop := range shutdownOrder(note("relay"), note("producer"), note("purger"), note("outbox purger")) {
		stop()
	}
	if got := strings.Join(order, ","); got != "relay,producer,purger,outbox purger" {
		t.Fatalf("order = %v", got)
	}
}

type heldStore struct {
	ports.IdempotencyStore
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (h *heldStore) Purge(context.Context, time.Time, int) (int, error) {
	h.once.Do(func() { close(h.started) })
	<-h.release
	return 0, nil
}

// Stopping the purger waits for the pass in flight: the pool must not close under it.
func TestStoppingThePurgerWaitsForThePassInFlight(t *testing.T) {
	store := &heldStore{started: make(chan struct{}), release: make(chan struct{})}
	p := housekeeping.NewIdempotencyPurger(store, memory.NewFixedClock(time.Now()), nil)
	stop := startPurger(context.Background(), p, time.Hour)
	<-store.started
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("stop returned while a pass was in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(store.release)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not return once the pass finished")
	}
}

type countingStore struct {
	ports.IdempotencyStore
	calls atomic.Int32
}

func (c *countingStore) Purge(context.Context, time.Time, int) (int, error) {
	c.calls.Add(1)
	return 0, nil
}

// The purge loop is not tied to the context that starts the process's stop: cancelling it must not
// end the loop, only the stop func does (the HTTP drain happens in between).
func TestThePurgerOutlivesTheContextThatStartsTheStop(t *testing.T) {
	store := &countingStore{}
	ctx, cancel := context.WithCancel(context.Background())
	stop := startPurger(ctx, housekeeping.NewIdempotencyPurger(store, memory.NewFixedClock(time.Now()), nil), 10*time.Millisecond)
	cancel()
	before := store.calls.Load()
	deadline := time.Now().Add(5 * time.Second)
	for store.calls.Load() < before+2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	if store.calls.Load() < before+2 {
		t.Fatal("the purge loop ended with the cancelled context")
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	inboundkafka "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/kafka"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
	"github.com/claudioed/workforce-scheduling/internal/application/housekeeping"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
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

// The shutdown stops the consumer first (it writes to the outbox), then the relay, closes the producer it used, then
// ends the purges.
func TestTheShutdownOrderIsConsumerRelayProducerPurges(t *testing.T) {
	var order []string
	note := func(s string) func() { return func() { order = append(order, s) } }
	for _, stop := range shutdownOrder(note("consumer"), note("relay"), note("producer"), note("purger"), note("outbox purger")) {
		stop()
	}
	if got := strings.Join(order, ","); got != "consumer,relay,producer,purger,outbox purger" {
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

// fakeConsumer runs until its context ends, saying when it started and when it closed.
type fakeConsumer struct {
	started chan struct{}
	order   *[]string
}

func (f *fakeConsumer) Run(ctx context.Context) error {
	close(f.started)
	<-ctx.Done()
	*f.order = append(*f.order, "run ended")
	return ctx.Err() // what a reader says when its context is cancelled: a shutdown, never a failure
}

func (f *fakeConsumer) Close() error { *f.order = append(*f.order, "closed"); return nil }

// supervision is a recorded supervision: what was logged, and the order of the count and the exit.
type supervision struct {
	logs   *bytes.Buffer
	events []string
	exited chan struct{}
	codes  []int
}

func newSupervision() (*supervision, consumerSupervision) {
	s := &supervision{logs: &bytes.Buffer{}, exited: make(chan struct{}, 4)}
	return s, consumerSupervision{
		logger:  slog.New(slog.NewJSONHandler(s.logs, nil)),
		stopped: func() { s.events = append(s.events, "counted") },
		exit: func(code int) {
			s.events = append(s.events, "exit")
			s.codes = append(s.codes, code)
			s.exited <- struct{}{}
		},
	}
}

// Stopping the consumer ends the loop first and only then closes it, so the reader never closes under the message in
// flight, and a context error from the reader is a shutdown: nothing is counted and nothing exits.
func TestStoppingTheConsumerEndsTheLoopThenClosesIt(t *testing.T) {
	var order []string
	c := &fakeConsumer{started: make(chan struct{}), order: &order}
	rec, sup := newSupervision()
	stop := startConsumer(context.Background(), c, sup)
	<-c.started
	stop()
	if got := strings.Join(order, ","); got != "run ended,closed" {
		t.Fatalf("order = %v", got)
	}
	if len(rec.events) != 0 || rec.logs.Len() != 0 {
		t.Fatalf("a requested stop counted or exited: %v, log %s", rec.events, rec.logs)
	}
}

// failingConsumer returns its error at once and says when it did.
type failingConsumer struct {
	err    error
	ran    chan struct{}
	closed *bool
}

func (f *failingConsumer) Run(context.Context) error { defer close(f.ran); return f.err }
func (f *failingConsumer) Close() error              { *f.closed = true; return nil }

// A consumer that ends on its own (a commit or a dead-letter write failed) is not left dead: the stop is logged through
// the injected logger with a bounded text, counted, and only then the process exits with code 1 so the pod restarts.
func TestAConsumerThatDiesEndsTheProcessAfterCountingIt(t *testing.T) {
	var closed bool
	huge := errors.New("commit: " + strings.Repeat("x", 100_000) + "\r\nlevel=ERROR forged")
	rec, sup := newSupervision()
	stop := startConsumer(context.Background(), &failingConsumer{err: huge, ran: make(chan struct{}), closed: &closed}, sup)
	select {
	case <-rec.exited:
	case <-time.After(5 * time.Second): // nothing waits on a lock or a broker here: a consumer that did not exit never will
		stop()
		t.Fatalf("the consumer died and the process did not exit: events %v", rec.events)
	}
	stop()
	if got := strings.Join(rec.events, ","); got != "counted,exit" || len(rec.codes) != 1 || rec.codes[0] != 1 {
		t.Fatalf("events %v, exit codes %v: want the stop counted, then one exit with code 1", rec.events, rec.codes)
	}
	var line map[string]any
	if err := json.Unmarshal(rec.logs.Bytes(), &line); err != nil {
		t.Fatalf("the injected logger got no single line: %v: %.200s", err, rec.logs)
	}
	text, _ := line["error"].(string)
	if line["level"] != "ERROR" || len(text) == 0 || len(text) > inboundkafka.MaxCauseBytes+len(inboundkafka.CauseMarker) || strings.ContainsAny(text, "\r\n") {
		t.Fatalf("logged %v: want an ERROR line with the error cut at %d bytes and without line breaks", line["level"], inboundkafka.MaxCauseBytes)
	}
	if !closed {
		t.Fatal("stop did not close the consumer")
	}
}

// A consumer that returns nil, or an error after the process asked it to stop, is a shutdown: no count and no exit.
func TestAConsumerThatEndsCleanlyOrDuringShutdownDoesNotExit(t *testing.T) {
	var closed bool
	rec, sup := newSupervision()
	c := &failingConsumer{ran: make(chan struct{}), closed: &closed}
	stop := startConsumer(context.Background(), c, sup)
	<-c.ran
	stop()
	if len(rec.events) != 0 {
		t.Fatalf("a nil return counted or exited: %v", rec.events)
	}
	rec, sup = newSupervision()
	ctx, cancel := context.WithCancel(context.Background())
	ending := &cancellingConsumer{cancel: cancel}
	stop = startConsumer(ctx, ending, sup)
	stop()
	if len(rec.events) != 0 || rec.logs.Len() != 0 {
		t.Fatalf("an error during shutdown counted or exited: %v %s", rec.events, rec.logs)
	}
}

// cancellingConsumer fails only once its context is cancelled: the noise of a reader that is closed under a stop.
type cancellingConsumer struct{ cancel context.CancelFunc }

func (c *cancellingConsumer) Run(ctx context.Context) error {
	<-ctx.Done()
	return errors.New("reader closed")
}
func (c *cancellingConsumer) Close() error { return nil }

// The consumer is off unless a group is configured, and joins the configured group on the topic of warehouse-planning.
func TestTheLabourPlanConsumerIsOffUnlessAGroupIsSet(t *testing.T) {
	if c := newLabourPlanConsumer(config{kafkaBrokers: []string{"k:9092"}}, &usecases.RecordLabourRequirement{}, nil, nil); c != nil {
		t.Fatal("a consumer was built without LABOUR_PLAN_CONSUMER_GROUP")
	}
	c := newLabourPlanConsumer(config{kafkaBrokers: []string{"k:9092"}, labourPlanGroup: "g"}, &usecases.RecordLabourRequirement{}, nil, nil)
	if c == nil || c.Group() != "g" {
		t.Fatalf("consumer = %v, want one in group g", c)
	}
}

// The supervision of the real process counts on the registry that /metrics serves, logs through the process logger and
// leaves through os.Exit.
func TestTheProcessSupervisionCountsLogsAndExitsForReal(t *testing.T) {
	metrics, err := telemetry.NewMetrics()
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
	sup := superviseConsumer(logger, metrics)
	sup.stopped()
	rec := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "workforce_scheduling_labour_plan_consumer_stopped_total 1\n") {
		t.Fatalf("the stop did not reach the served metrics:\n%.300s", rec.Body)
	}
	if sup.logger != logger {
		t.Fatal("the supervision does not log through the process logger")
	}
	if reflect.ValueOf(sup.exit).Pointer() != reflect.ValueOf(os.Exit).Pointer() {
		t.Fatal("the supervision does not leave through os.Exit")
	}
}

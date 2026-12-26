package housekeeping_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/housekeeping"
)

// fakeOutbox answers PurgePublished from a script of batch sizes and records what it was asked.
type fakeOutbox struct {
	answers []int
	err     error
	cutoffs []time.Time
	limits  []int
	calls   atomic.Int32
}

func (f *fakeOutbox) PurgePublished(_ context.Context, cutoff time.Time, limit int) (int, error) {
	f.calls.Add(1)
	f.cutoffs = append(f.cutoffs, cutoff)
	f.limits = append(f.limits, limit)
	if len(f.answers) == 0 {
		return 0, f.err
	}
	n := f.answers[0]
	f.answers = f.answers[1:]
	return n, f.err
}

type countObserver struct {
	batches []int
	passes  atomic.Int32
	seen    chan struct{} // a nil one is never signalled
}

func (c *countObserver) OutboxPurged(n int) { c.batches = append(c.batches, n) }
func (c *countObserver) OutboxPurgePass() {
	c.passes.Add(1)
	select {
	case c.seen <- struct{}{}:
	default:
	}
}

var outboxNow = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func TestOutboxPurgeCutoffIsNowMinusTheRetention(t *testing.T) {
	store := &fakeOutbox{}
	p := housekeeping.NewOutboxPurger(store, memory.NewFixedClock(outboxNow), 72*time.Hour, nil)
	if _, err := p.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := outboxNow.Add(-72 * time.Hour); len(store.cutoffs) != 1 || !store.cutoffs[0].Equal(want) || store.limits[0] != housekeeping.DefaultBatch {
		t.Fatalf("cutoffs %v limits %v, want %v and one batch of %d", store.cutoffs, store.limits, want, housekeeping.DefaultBatch)
	}
}

func TestOutboxPurgeWorksBatchByBatchUntilAShortOne(t *testing.T) {
	obs := &countObserver{}
	store := &fakeOutbox{answers: []int{3, 3, 1}}
	p := housekeeping.NewOutboxPurger(store, memory.NewFixedClock(outboxNow), time.Hour, obs)
	p.Batch = 3
	n, err := p.Pass(context.Background())
	if err != nil || n != 7 || len(store.limits) != 3 {
		t.Fatalf("Pass = %d, %v after %d batches, want 7 rows in 3 batches", n, err, len(store.limits))
	}
	if len(obs.batches) != 3 || obs.batches[0] != 3 || obs.batches[2] != 1 {
		t.Fatalf("observed %v", obs.batches)
	}
}

func TestOutboxPurgeIsBoundedByTheBatchesOfAPass(t *testing.T) {
	store := &fakeOutbox{answers: []int{2, 2, 2, 2, 2, 2}}
	p := housekeeping.NewOutboxPurger(store, memory.NewFixedClock(outboxNow), time.Hour, nil)
	p.Batch, p.MaxBatches = 2, 4
	n, err := p.Pass(context.Background())
	if err != nil || n != 8 || len(store.limits) != 4 {
		t.Fatalf("Pass = %d, %v after %d batches, want 8 rows in 4 batches", n, err, len(store.limits))
	}
}

func TestOutboxPurgeKeepsWhatAFailedBatchRemovedAndStops(t *testing.T) {
	obs := &countObserver{}
	boom := errors.New("boom")
	store := &fakeOutbox{answers: []int{3, 2}, err: boom}
	p := housekeeping.NewOutboxPurger(store, memory.NewFixedClock(outboxNow), time.Hour, obs)
	p.Batch = 3
	n, err := p.Pass(context.Background())
	if !errors.Is(err, boom) || n != 3 || len(store.limits) != 1 || len(obs.batches) != 1 {
		t.Fatalf("Pass = %d, %v after %d batches, observed %v", n, err, len(store.limits), obs.batches)
	}
}

func TestOutboxPurgeStopsOnACancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	store := &fakeOutbox{answers: []int{5}}
	p := housekeeping.NewOutboxPurger(store, memory.NewFixedClock(outboxNow), time.Hour, nil)
	if _, err := p.Pass(ctx); !errors.Is(err, context.Canceled) || len(store.limits) != 0 {
		t.Fatalf("Pass = %v after %d batches", err, len(store.limits))
	}
}

// runUntil starts the loop and returns once the observer heard of n passes; stop cancels it and waits for Run to return.
// It waits on the observer's signal, never on a sleep.
func runUntil(t *testing.T, p *housekeeping.OutboxPurger, obs *countObserver, n int) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); p.Run(ctx, time.Millisecond) }()
	for i := 0; i < n; i++ {
		select {
		case <-obs.seen:
		case <-time.After(10 * time.Second):
			cancel()
			t.Fatalf("only %d passes were reported", obs.passes.Load())
		}
	}
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("Run did not return after its context ended")
		}
	}
}

func TestOutboxPurgeRunPassesAtOnceAndEveryInterval(t *testing.T) {
	obs := &countObserver{seen: make(chan struct{}, 100)}
	store := &fakeOutbox{}
	p := housekeeping.NewOutboxPurger(store, memory.NewFixedClock(outboxNow), time.Hour, obs)
	runUntil(t, p, obs, 3)()
	if store.calls.Load() < 3 {
		t.Fatalf("Run passed %d times", store.calls.Load())
	}
}

// Every finished pass of the loop is reported, the first one at once: the observer hears of one pass per call of
// the store, failed passes included, and of no pass the store was never asked for (the one the loop may start
// as its context ends).
func TestOutboxPurgeRunReportsEveryFinishedPass(t *testing.T) {
	obs := &countObserver{seen: make(chan struct{}, 100)}
	store := &fakeOutbox{err: errors.New("db down")}
	p := housekeeping.NewOutboxPurger(store, memory.NewFixedClock(outboxNow), time.Hour, obs)
	runUntil(t, p, obs, 3)()
	if got, calls := obs.passes.Load(), store.calls.Load(); got < 3 || got != calls {
		t.Fatalf("%d passes reported for %d store calls, want at least 3 and exactly the calls", got, calls)
	}
}

// A pass the context ended before the store was asked is not a finished pass: the pass counter stays as it was.
func TestOutboxPurgeRunReportsNoPassTheContextEndedBeforeTheStoreWasAsked(t *testing.T) {
	obs := &countObserver{}
	store := &fakeOutbox{}
	p := housekeeping.NewOutboxPurger(store, memory.NewFixedClock(outboxNow), time.Hour, obs)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p.Run(ctx, time.Hour) // a cancelled context: Run passes once and returns
	if obs.passes.Load() != 0 || store.calls.Load() != 0 {
		t.Fatalf("%d passes reported, %d store calls; want none of either", obs.passes.Load(), store.calls.Load())
	}
}

// cancelling cancels the context from inside the store call, and answers as the store was told to.
type cancellingOutbox struct {
	cancel func()
	n      int
	err    error
	calls  int
}

func (c *cancellingOutbox) PurgePublished(context.Context, time.Time, int) (int, error) {
	c.calls++
	c.cancel()
	return c.n, c.err
}

// The context ends inside the store call. A call that deleted nothing and failed with the context's error is an
// abandoned pass (not reported); one that answered is a finished pass (reported) whatever the context did meanwhile.
func TestOutboxPurgeRunReportsAPassOnlyIfTheContextDidNotEndIt(t *testing.T) {
	boom := errors.New("db down")
	for name, c := range map[string]struct {
		n    int
		err  error
		want int32
	}{
		"nothing deleted, the context's error":   {0, context.Canceled, 0},
		"something deleted, the context's error": {2, context.Canceled, 1},
		"answered while the context ended":       {0, nil, 1},
		"failed for its own reason":              {0, boom, 1},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			obs := &countObserver{}
			store := &cancellingOutbox{cancel: cancel, n: c.n, err: c.err}
			p := housekeeping.NewOutboxPurger(store, memory.NewFixedClock(outboxNow), time.Hour, obs)
			p.Batch = 100
			p.Run(ctx, time.Hour)
			if store.calls != 1 || obs.passes.Load() != c.want {
				t.Fatalf("%d store calls, %d passes reported, want 1 and %d", store.calls, obs.passes.Load(), c.want)
			}
		})
	}
}

func TestTheOutboxRetentionDefaultIsSevenDays(t *testing.T) {
	if housekeeping.DefaultOutboxRetention != 7*24*time.Hour {
		t.Fatalf("DefaultOutboxRetention = %v", housekeeping.DefaultOutboxRetention)
	}
}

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
}

func (c *countObserver) OutboxPurged(n int) { c.batches = append(c.batches, n) }
func (c *countObserver) OutboxPurgePass()   { c.passes.Add(1) }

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

func TestOutboxPurgeRunPassesAtOnceAndEveryInterval(t *testing.T) {
	store := &fakeOutbox{}
	p := housekeeping.NewOutboxPurger(store, memory.NewFixedClock(outboxNow), time.Hour, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx, 5*time.Millisecond); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if store.calls.Load() >= 3 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	<-done
	if store.calls.Load() < 3 {
		t.Fatalf("Run passed %d times", store.calls.Load())
	}
}

// Every finished pass of the loop is reported, the first one at once: the observer hears of one pass per call of
// the store, failed passes included.
func TestOutboxPurgeRunReportsEveryFinishedPass(t *testing.T) {
	obs := &countObserver{}
	store := &fakeOutbox{err: errors.New("db down")}
	p := housekeeping.NewOutboxPurger(store, memory.NewFixedClock(outboxNow), time.Hour, obs)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx, 5*time.Millisecond); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for obs.passes.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	<-done
	if got, calls := obs.passes.Load(), store.calls.Load(); got < 3 || got > calls {
		t.Fatalf("%d passes reported for %d store calls, want at least 3 and no more than the calls", got, calls)
	}
}

func TestTheOutboxRetentionDefaultIsSevenDays(t *testing.T) {
	if housekeeping.DefaultOutboxRetention != 7*24*time.Hour {
		t.Fatalf("DefaultOutboxRetention = %v", housekeeping.DefaultOutboxRetention)
	}
}

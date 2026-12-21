package housekeeping_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/housekeeping"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
)

var now = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// counter records what the purger reports.
type counter struct {
	mu      sync.Mutex
	batches []int
}

func (c *counter) IdempotencyPurged(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.batches = append(c.batches, n)
}

func (c *counter) total() (sum int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, n := range c.batches {
		sum += n
	}
	return sum
}

func seed(t *testing.T, s ports.IdempotencyStore, key string, age time.Duration) {
	t.Helper()
	if err := s.Save(context.Background(), repository.IdempotencyRecord{Key: key, Fingerprint: "fp", Status: 201, CreatedAt: now.Add(-age)}); err != nil {
		t.Fatal(err)
	}
}

func present(t *testing.T, s ports.IdempotencyStore, key string, age time.Duration) bool {
	t.Helper()
	_, found, err := s.Lookup(context.Background(), key, now.Add(-age).Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func newPurger(store ports.IdempotencyStore, obs housekeeping.PurgeObserver) *housekeeping.IdempotencyPurger {
	return housekeeping.NewIdempotencyPurger(store, memory.NewFixedClock(now), obs)
}

// A pass removes what is older than the window plus the grace and nothing else, and reports it.
func TestAPassRemovesOnlyWhatIsPastTheWindowAndTheGrace(t *testing.T) {
	store := memory.NewStore().Idempotency()
	h := time.Hour
	seed(t, store, "old", 25*h)
	seed(t, store, "just-past-the-window", 24*h+time.Minute)
	seed(t, store, "past-the-grace", 24*h+housekeeping.DefaultGrace+time.Minute)
	seed(t, store, "recent", 23*h)
	seed(t, store, "new", 0)
	obs := &counter{}
	n, err := newPurger(store, obs).Pass(context.Background())
	if err != nil || n != 2 || obs.total() != 2 {
		t.Fatalf("pass = %d, %v, reported %d; want 2 rows", n, err, obs.total())
	}
	for key, want := range map[string]bool{"old": false, "past-the-grace": false, "just-past-the-window": true, "recent": true, "new": true} {
		age := map[string]time.Duration{"old": 25 * h, "past-the-grace": 24*h + housekeeping.DefaultGrace + time.Minute, "just-past-the-window": 24*h + time.Minute, "recent": 23 * h, "new": 0}[key]
		if got := present(t, store, key, age); got != want {
			t.Errorf("%s present = %v, want %v", key, got, want)
		}
	}
}

// A pass works in batches of at most Batch rows and at most MaxBatches batches, then stops: what is
// left waits for the next pass.
func TestAPassIsBoundedInBatchesAndInBatchesPerPass(t *testing.T) {
	store := memory.NewStore().Idempotency()
	for _, k := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		seed(t, store, k, 48*time.Hour)
	}
	obs := &counter{}
	p := newPurger(store, obs)
	p.Batch, p.MaxBatches = 2, 3
	if n, err := p.Pass(context.Background()); err != nil || n != 6 {
		t.Fatalf("first pass = %d, %v; want 6 (3 batches of 2)", n, err)
	}
	if got := obs.batches; len(got) != 3 || got[0] != 2 || got[1] != 2 || got[2] != 2 {
		t.Fatalf("batches reported = %v, want [2 2 2]", got)
	}
	if n, err := p.Pass(context.Background()); err != nil || n != 1 {
		t.Fatalf("second pass = %d, %v; want the last row", n, err)
	}
	if n, err := p.Pass(context.Background()); err != nil || n != 0 {
		t.Fatalf("third pass = %d, %v; want nothing", n, err)
	}
	if len(obs.batches) != 4 {
		t.Fatalf("an empty pass reported a batch: %v", obs.batches)
	}
}

// failingStore answers every purge with an error after one good batch.
type failingStore struct {
	ports.IdempotencyStore
	calls int
}

func (f *failingStore) Purge(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	f.calls++
	if f.calls == 1 {
		return limit, nil
	}
	return 0, errors.New("database is gone")
}

func TestAPassReportsWhatItDeletedBeforeAnError(t *testing.T) {
	obs := &counter{}
	p := newPurger(&failingStore{}, obs)
	p.Batch = 5
	n, err := p.Pass(context.Background())
	if err == nil || n != 5 || obs.total() != 5 {
		t.Fatalf("pass = %d, %v, reported %d; want 5 rows and the error", n, err, obs.total())
	}
}

func TestACancelledPassStopsBetweenBatches(t *testing.T) {
	store := memory.NewStore().Idempotency()
	for _, k := range []string{"a", "b", "c", "d"} {
		seed(t, store, k, 48*time.Hour)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := newPurger(store, nil)
	p.Batch = 1
	if n, err := p.Pass(ctx); !errors.Is(err, context.Canceled) || n != 0 {
		t.Fatalf("pass on a cancelled context = %d, %v", n, err)
	}
}

// slowStore counts purges and can hold one.
type slowStore struct {
	ports.IdempotencyStore
	calls   atomic.Int32
	hold    chan struct{}
	started chan struct{}
}

func (s *slowStore) Purge(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	if s.calls.Add(1) == 1 && s.started != nil {
		close(s.started)
		<-s.hold
	}
	return 0, nil
}

// Run passes at once, then every interval, and returns when its context is cancelled.
func TestRunPassesAtStartAndEveryIntervalUntilCancelled(t *testing.T) {
	store := &slowStore{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { newPurger(store, nil).Run(ctx, 10*time.Millisecond); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for store.calls.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if store.calls.Load() < 3 {
		t.Fatalf("only %d passes ran", store.calls.Load())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the cancellation")
	}
	after := store.calls.Load()
	time.Sleep(50 * time.Millisecond)
	if store.calls.Load() != after {
		t.Fatal("Run kept passing after it returned")
	}
}

// Run does not return while a pass is in flight: the caller closes the pool after it.
func TestRunReturnsOnlyAfterTheInFlightPassFinished(t *testing.T) {
	store := &slowStore{hold: make(chan struct{}), started: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { newPurger(store, nil).Run(ctx, time.Hour); close(done) }()
	<-store.started
	cancel()
	select {
	case <-done:
		t.Fatal("Run returned while a pass was still in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(store.hold)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return once the pass finished")
	}
}

// callCounter counts the batches a pass asks the store for.
type callCounter struct {
	ports.IdempotencyStore
	calls int
}

func (c *callCounter) Purge(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	c.calls++
	return c.IdempotencyStore.Purge(ctx, cutoff, limit)
}

// A short batch ends the pass: a table with nothing to purge costs one query, not MaxBatches.
func TestAShortBatchEndsThePass(t *testing.T) {
	store := &callCounter{IdempotencyStore: memory.NewStore().Idempotency()}
	seed(t, store, "a", 48*time.Hour)
	p := newPurger(store, nil)
	p.Batch = 2
	if n, err := p.Pass(context.Background()); err != nil || n != 1 || store.calls != 1 {
		t.Fatalf("pass = %d, %v after %d batches; want 1 row in 1 batch", n, err, store.calls)
	}
	store.calls = 0
	if n, err := p.Pass(context.Background()); err != nil || n != 0 || store.calls != 1 {
		t.Fatalf("empty pass = %d, %v after %d batches; want 0 rows in 1 batch", n, err, store.calls)
	}
}

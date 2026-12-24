package housekeeping_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/housekeeping"
)

type scriptedPasser struct {
	calls atomic.Int64
	err   error
	rows  int
}

func (p *scriptedPasser) Pass(context.Context) (int, error) {
	p.calls.Add(1)
	return p.rows, p.err
}

type passCounter struct {
	passes, rows atomic.Int64
	seen         chan struct{}
}

func (c *passCounter) SweepPass(rows int) {
	c.passes.Add(1)
	c.rows.Add(int64(rows))
	select {
	case c.seen <- struct{}{}:
	default:
	}
}

// The loop passes at once and then at every tick, the observer hears of every pass (a failed or empty one too), and Run
// returns after the pass in flight once the context ends. The test waits on the pass counter, never on a sleep.
func TestTheSweeperPassesAtOnceAndEveryIntervalUntilCancelled(t *testing.T) {
	p := &scriptedPasser{rows: 2, err: errors.New("down")}
	obs := &passCounter{seen: make(chan struct{}, 100)}
	s := &housekeeping.AdherenceSweeper{Sweep: p, Observer: obs}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx, 5*time.Millisecond) }()
	for i := 0; i < 3; i++ {
		select {
		case <-obs.seen:
		case <-time.After(10 * time.Second):
			t.Fatalf("only %d passes were observed", obs.passes.Load())
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after its context ended")
	}
	if p.calls.Load() < 3 || obs.passes.Load() != p.calls.Load() || obs.rows.Load() != 2*p.calls.Load() {
		t.Fatalf("calls %d, observed passes %d, rows %d", p.calls.Load(), obs.passes.Load(), obs.rows.Load())
	}
}

func TestTheSweeperWorksWithoutAnObserver(t *testing.T) {
	p := &scriptedPasser{}
	ctx, cancel := context.WithCancel(context.Background())
	s := &housekeeping.AdherenceSweeper{Sweep: &cancelling{p: p, cancel: cancel}}
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx, time.Hour) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
	if p.calls.Load() != 1 {
		t.Fatalf("a pass at once, and none after the context ended: %d", p.calls.Load())
	}
}

// cancelling ends the context of the loop from inside its first pass.
type cancelling struct {
	p      *scriptedPasser
	cancel func()
}

func (c *cancelling) Pass(ctx context.Context) (int, error) {
	defer c.cancel()
	return c.p.Pass(ctx)
}

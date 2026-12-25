package housekeeping_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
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

// captured is a log handler that keeps what it was given and says when the first record came.
type captured struct {
	mu    sync.Mutex
	attrs map[string]string
	first chan struct{}
	once  sync.Once
}

func (c *captured) Enabled(context.Context, slog.Level) bool { return true }
func (c *captured) WithAttrs([]slog.Attr) slog.Handler       { return c }
func (c *captured) WithGroup(string) slog.Handler            { return c }
func (c *captured) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	c.attrs = map[string]string{"msg": r.Message}
	r.Attrs(func(a slog.Attr) bool { c.attrs[a.Key] = a.Value.String(); return true })
	c.mu.Unlock()
	c.once.Do(func() { close(c.first) })
	return nil
}

// A failed pass is logged with the text of its error bounded and without a line break, whatever the store quoted, and with
// no text of it at all when nothing bounds it.
func TestAFailedPassIsLoggedBoundedAndWithoutLineBreaks(t *testing.T) {
	huge := errors.New("update: " + strings.Repeat("x", 100_000) + "\r\nlevel=ERROR forged")
	cut := func(err error) string {
		s := err.Error()
		if len(s) > 64 {
			s = s[:64]
		}
		return s + "\r\n" // a bound that leaves a line break: the log call strips it itself
	}
	for name, c := range map[string]struct {
		bound func(error) string
		want  func(string) bool
	}{
		"bounded": {cut, func(s string) bool {
			return len(s) < 100 && !strings.ContainsAny(s, "\r\n") && strings.HasPrefix(s, "update: x")
		}},
		"unbounded": {nil, func(s string) bool { return !strings.Contains(s, "forged") && !strings.Contains(s, "xxxx") }},
	} {
		t.Run(name, func(t *testing.T) {
			h := &captured{first: make(chan struct{})}
			s := &housekeeping.AdherenceSweeper{Sweep: &scriptedPasser{err: huge}, Logger: slog.New(h), Bound: c.bound}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); s.Run(ctx, time.Hour) }()
			select {
			case <-h.first:
			case <-time.After(10 * time.Second):
				t.Fatal("nothing was logged")
			}
			cancel()
			<-done
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.attrs["msg"] != "adherence sweep failed" || !c.want(h.attrs["error"]) {
				t.Fatalf("logged %v", h.attrs)
			}
		})
	}
}

// endingPasser cancels the context from inside its pass and answers as it was told to.
type endingPasser struct {
	cancel func()
	rows   int
	err    error
	calls  int
}

func (p *endingPasser) Pass(context.Context) (int, error) {
	p.calls++
	p.cancel()
	return p.rows, p.err
}

// A pass the context ended before it judged a row is not a finished pass, so the observer does not hear of it; one that
// judged rows, or answered, is reported with its rows whatever the context did meanwhile.
func TestTheSweeperReportsAPassOnlyIfTheContextDidNotEndItEmpty(t *testing.T) {
	for name, c := range map[string]struct {
		rows   int
		err    error
		passes int64
	}{
		"nothing judged, the context's error":   {0, context.Canceled, 0},
		"something judged, the context's error": {2, context.Canceled, 1},
		"answered while the context ended":      {0, nil, 1},
		"failed for its own reason":             {0, errors.New("down"), 1},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			p := &endingPasser{cancel: cancel, rows: c.rows, err: c.err}
			obs := &passCounter{seen: make(chan struct{}, 10)}
			(&housekeeping.AdherenceSweeper{Sweep: p, Observer: obs}).Run(ctx, time.Hour)
			if p.calls != 1 || obs.passes.Load() != c.passes || obs.rows.Load() != int64(c.rows)*c.passes {
				t.Fatalf("%d passes, %d reported with %d rows; want 1 and %d", p.calls, obs.passes.Load(), obs.rows.Load(), c.passes)
			}
		})
	}
}

// Run on a context that has ended passes once and reports nothing: the pass did nothing.
func TestTheSweeperReportsNoPassOnAContextThatHasEnded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	obs := &passCounter{seen: make(chan struct{}, 10)}
	p := &endingPasser{cancel: cancel, err: ctx.Err()}
	(&housekeeping.AdherenceSweeper{Sweep: p, Observer: obs}).Run(ctx, time.Hour)
	if obs.passes.Load() != 0 {
		t.Fatalf("%d passes reported for a context that had ended", obs.passes.Load())
	}
}

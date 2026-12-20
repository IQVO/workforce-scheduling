package repocontract

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

const writers = 8

// race runs fn on n goroutines released together and returns what each returned. fn must not
// call t.Fatal: it runs off the test goroutine.
func race(n int, fn func(i int) error) []error {
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = fn(i)
		}()
	}
	close(start)
	wg.Wait()
	return errs
}

// halfHours is the distance, in half hours, between the original window of the shift under test
// and the one writer i asks for.
func halfHours(i int) time.Duration { return time.Duration(i) * 30 * time.Minute }

// movedWindows returns one distinct window per writer, none equal to the 08:00-16:00 original.
func movedWindows(t *testing.T, n int) []calendar.Window {
	t.Helper()
	out := make([]calendar.Window, n)
	for i := range out {
		out[i] = calendar.Window{
			Start: instant(t, "2026-12-21T09:00:00Z").Add(halfHours(i)),
			End:   instant(t, "2026-12-21T17:00:00Z").Add(halfHours(i)),
		}
	}
	return out
}

// countWinners fails on any loser that is not refused with want and returns how many succeeded.
func countWinners(t *testing.T, errs []error, want error) int {
	t.Helper()
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, want):
			t.Fatalf("a losing writer got %v, want %v", err, want)
		}
	}
	return won
}

// Writers racing to insert shifts on one natural key: exactly one wins, the rest are refused with
// ErrShiftAlreadyScheduled, and one row remains.
func concurrentSameKey(t *testing.T, e Env) {
	ctx := context.Background()
	shifts := make([]*calendar.ScheduledShift, writers)
	for i := range shifts {
		shifts[i] = declared(t, i+1, "S1", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z")
	}
	errs := race(writers, func(i int) error {
		return e.UoW.Do(ctx, func(ctx context.Context) error { return e.Shifts.Save(ctx, shifts[i], 0) })
	})
	if won := countWinners(t, errs, calendar.ErrShiftAlreadyScheduled); won != 1 {
		t.Fatalf("%d writers won, want exactly 1", won)
	}
	if rows := list(t, e, repository.ShiftFilter{Site: site, Limit: 100}); len(rows) != 1 {
		t.Fatalf("%d rows remain, want 1", len(rows))
	}
}

// Writers that load the shift with GetForUpdate inside a unit of work are serialised: none is
// refused and each sees the version the one before it saved.
func concurrentLockedUpdates(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.Shifts.Save(ctx, declared(t, 1, "S1", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z"), 0))
	const n = 6
	windows := movedWindows(t, n)
	errs := race(n, func(i int) error {
		return e.UoW.Do(ctx, func(ctx context.Context) error {
			s, err := e.Shifts.GetForUpdate(ctx, id(1))
			if err != nil {
				return err
			}
			loaded := int64(s.Version())
			if err := s.Reschedule(created, windows[i], nil); err != nil {
				return err
			}
			return e.Shifts.Save(ctx, s, loaded)
		})
	})
	for _, err := range errs {
		if err != nil {
			t.Fatalf("a locked update was refused: %v", err)
		}
	}
	if got, err := e.Shifts.Get(ctx, id(1)); err != nil || got.Version() != n+1 {
		t.Fatalf("final shift = %+v, %v; want version %d", got, err, n+1)
	}
}

// Writers that all loaded version 1 and then save: one wins, the others get ErrConcurrentUpdate.
func concurrentStaleUpdates(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.Shifts.Save(ctx, declared(t, 1, "S1", "2026-12-21T08:00:00Z", "2026-12-21T16:00:00Z"), 0))
	windows := movedWindows(t, writers)
	loaded := make([]*calendar.ScheduledShift, writers)
	for i := range loaded {
		s, err := e.Shifts.Get(ctx, id(1))
		must(t, err)
		must(t, s.Reschedule(created, windows[i], nil))
		loaded[i] = s
	}
	errs := race(writers, func(i int) error { return e.Shifts.Save(ctx, loaded[i], 1) })
	if won := countWinners(t, errs, calendar.ErrConcurrentUpdate); won != 1 {
		t.Fatalf("%d writers won, want exactly 1", won)
	}
}

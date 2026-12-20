//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// allowed reports whether err is the refusal a losing writer may legitimately get; a deadlock
// (SQLSTATE 40P01) or any database error is never allowed.
func allowed(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return false
	}
	return err == nil || errors.Is(err, calendar.ErrConcurrentUpdate) || errors.Is(err, calendar.ErrShiftAlreadyScheduled)
}

// Writers that take the pattern first and then the shifts (ScheduleRange), writers that take one
// shift (RescheduleShift, CancelShift) and writers that take the pattern alone (RedefinePattern)
// run together on real transactions: none deadlocks, and the pattern lock makes the ranges that
// overlap build each date once.
func TestParallelWritersOfOnePatternDoNotDeadlock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	w := newWired(t)
	w.define(t, "DAY", lisbonDays())
	seed, err := w.svc.ScheduleRange(ctx, "WH1", "DAY", "2026-12-21", "2026-12-25")
	if err != nil {
		t.Fatal(err)
	}
	ranges := [][2]string{{"2026-12-28", "2027-01-08"}, {"2027-01-04", "2027-01-15"}, {"2026-12-28", "2027-01-15"}, {"2027-01-11", "2027-01-22"}}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	run := func(name string, fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(); err != nil {
				mu.Lock()
				errs = append(errs, fmt.Errorf("%s: %w", name, err))
				mu.Unlock()
			}
		}()
	}
	for i, r := range ranges {
		run(fmt.Sprintf("range %d", i), func() error {
			_, err := w.svc.ScheduleRange(ctx, "WH1", "DAY", r[0], r[1])
			return err
		})
	}
	for i := range 3 {
		spec := lisbonDays()
		spec.Name = fmt.Sprintf("Day v%d", i)
		run(fmt.Sprintf("redefine %d", i), func() error {
			_, err := w.svc.RedefinePattern(ctx, usecases.RedefinePatternCmd{Site: "WH1", Code: "DAY", PatternSpec: spec})
			return err
		})
	}
	for i, sh := range seed.Created[:3] {
		run(fmt.Sprintf("cancel %d", i), func() error {
			_, err := w.svc.CancelShift(ctx, sh.Id, "SITE_CLOSED")
			return err
		})
	}
	wg.Wait()
	for _, err := range errs {
		if !allowed(err) {
			t.Errorf("a writer failed other than by a refusal of the port: %v", err)
		}
	}
	// 28 Dec-22 Jan: 20 weekdays; the five seeded ones make 25.
	if got := len(storedShifts(t, w.pool)); got != 25 {
		t.Fatalf("%d shift rows, want 25: each weekday exactly once", got)
	}
}

// Writers of the very same range wait on the pattern lock one after the other: the first builds
// every date and the others skip them all, with no refusal at all.
func TestParallelRangesOfTheSamePatternSerialiseOnTheLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	w := newWired(t)
	w.define(t, "DAY", lisbonDays())
	const writers = 6
	created := make([]int, writers)
	skipped := make([]int, writers)
	errs := make([]error, writers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			out, err := w.svc.ScheduleRange(ctx, "WH1", "DAY", "2026-12-21", "2027-01-15")
			errs[i], created[i], skipped[i] = err, len(out.Created), len(out.Skipped)
		}()
	}
	close(start)
	wg.Wait()
	builders, total := 0, 0
	for i := range writers {
		if errs[i] != nil {
			t.Fatalf("writer %d: %v", i, errs[i])
		}
		if created[i] > 0 {
			builders++
		}
		total += created[i]
	}
	if builders != 1 || total != 20 {
		t.Fatalf("%d writers built %d shifts (created %v, skipped %v); want one writer building the 20 weekdays", builders, total, created, skipped)
	}
}

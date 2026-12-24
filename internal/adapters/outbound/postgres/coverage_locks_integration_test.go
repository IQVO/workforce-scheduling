//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// holder keeps units of work open until it is told to let them go. The release happens exactly once and on every exit
// of the test, and BEFORE the wait for the goroutines, in ONE cleanup function: cleanups run last in first out, so a wait
// registered after the release would run before it and hang the package on the first failed assertion.
type holder struct {
	t       *testing.T
	release chan struct{}
	once    sync.Once
	wg      sync.WaitGroup
}

func newHolder(t *testing.T) *holder {
	h := &holder{t: t, release: make(chan struct{})}
	t.Cleanup(func() { h.free(); h.wg.Wait() })
	return h
}

func (h *holder) free() { h.once.Do(func() { close(h.release) }) }

// run starts fn in a goroutine the cleanup waits for and returns the channel that closes when fn returns.
func (h *holder) run(fn func()) <-chan struct{} {
	done := make(chan struct{})
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		defer close(done)
		fn()
	}()
	return done
}

// await waits for ch for at most 30 seconds; on a miss it frees the holders first, then fails.
func (h *holder) await(ch <-chan struct{}, what string) {
	h.t.Helper()
	select {
	case <-ch:
	case <-time.After(30 * time.Second):
		h.free()
		h.t.Fatalf("%s did not happen within 30 s", what)
	}
}

// awaitLockWait returns once a backend of the database waits on a lock in a statement that contains match. It fails at
// once if the party that should be waiting has ended first (the lock was not taken), or after 30 seconds. The poll reads
// an observable of the database: the wait itself is what it looks for, never a sleep that stands for "it has started".
func (h *holder) awaitLockWait(pool *pgxpool.Pool, ended <-chan struct{}, match string) {
	h.t.Helper()
	deadline := time.After(30 * time.Second)
	for {
		var n int
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%' || $1 || '%'`, match).Scan(&n); err != nil {
			h.free()
			h.t.Fatal(err)
		}
		if n > 0 {
			return
		}
		select {
		case <-ended:
			h.free()
			h.t.Fatal("the second party finished while the first still held its transaction: its lock is gone")
		case <-deadline:
			h.free()
			h.t.Fatal("the second party neither finished nor waited on a lock")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func target(shift string) coverage.Target {
	return coverage.Target{Key: coverage.Key{Shift: shared.ScheduledShiftId(shift), Path: "PICK"}, Site: "WH1"}
}

// Two refreshes of one row never overlap: the second waits for the first transaction to end. The row exists and is
// current before the test starts, so the wait is the row lock the refresh takes itself, not the insert of a new row.
func TestTwoRefreshesOfOneRowDoNotOverlap(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	projector, uow := postgres.NewCoverageProjector(pool), postgres.NewUnitOfWork(pool)
	if _, err := projector.Refresh(ctx, []coverage.Target{target(coverageShift)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h, holding := newHolder(t), make(chan struct{})
	h.run(func() {
		_ = uow.Do(ctx, func(ctx context.Context) error {
			if _, err := projector.Refresh(ctx, []coverage.Target{target(coverageShift)}, time.Now()); err != nil {
				t.Error(err)
			}
			close(holding)
			<-h.release
			return nil
		})
	})
	h.await(holding, "the first refresh holding its lock")
	second := h.run(func() {
		if _, err := projector.Refresh(ctx, []coverage.Target{target(coverageShift)}, time.Now()); err != nil {
			t.Error(err)
		}
	})
	h.awaitLockWait(pool, second, "FOR UPDATE")
	h.free()
	h.await(second, "the second refresh ending after the first did")
}

// The rows of a refresh are taken in ascending key order: a refresh of {A, B} while another transaction holds B already
// holds A while it waits for B. Two writers that take the same rows in two orders can deadlock; one order cannot.
func TestARefreshLocksTheSmallerKeyBeforeWaitingForTheLarger(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	projector, uow := postgres.NewCoverageProjector(pool), postgres.NewUnitOfWork(pool)
	a, b := target("0194f3c2-7b1a-7c3e-8a5d-00000000000a"), target("0194f3c2-7b1a-7c3e-8a5d-00000000000b")
	if _, err := projector.Refresh(ctx, []coverage.Target{a, b}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h, holding := newHolder(t), make(chan struct{})
	h.run(func() {
		_ = uow.Do(ctx, func(ctx context.Context) error {
			tx, _ := pgtx.From(ctx)
			if _, err := tx.Exec(ctx, `SELECT 1 FROM coverage WHERE scheduled_shift_id = $1::uuid FOR UPDATE`, b.Key.Shift.String()); err != nil {
				t.Error(err)
			}
			close(holding)
			<-h.release
			return nil
		})
	})
	h.await(holding, "the holder taking B")
	second := h.run(func() { _, _ = projector.Refresh(ctx, []coverage.Target{b, a}, time.Now()) })
	h.awaitLockWait(pool, second, "FOR UPDATE")
	// the refresh waits for B: A must be held by it already
	conn, err := pool.Acquire(ctx)
	if err != nil {
		h.free()
		t.Fatal(err)
	}
	_, lockErr := conn.Exec(ctx, `SELECT 1 FROM coverage WHERE scheduled_shift_id = $1::uuid FOR UPDATE NOWAIT`, a.Key.Shift.String())
	conn.Release()
	h.free()
	h.await(second, "the refresh ending after the holder let go")
	if lockErr == nil {
		t.Fatal("A was free while the refresh waited for B: the rows are not locked in ascending key order")
	}
}

// holdAfterSave is a plan copy that lets its transaction hang on after the save, with the plan written and not yet
// committed.
type holdAfterSave struct {
	ports.RequirementCopy
	saved   chan struct{}
	release <-chan struct{}
}

func (h holdAfterSave) Save(ctx context.Context, r coverage.Requirement, at time.Time) (bool, error) {
	ok, err := h.RequirementCopy.Save(ctx, r, at)
	close(h.saved)
	<-h.release
	return ok, err
}

// A plan (version 1, shift X) saved by one consumer and not yet committed, while a second consumer applies version 2 of
// the same plan key naming shift Y: the second has to see version 1 (it waits for the first, on the lock of the plan key)
// so that it also refreshes X, which the plan left. Without that lock it reads nothing, refreshes only Y, and X keeps the
// heads of a plan that has moved away.
func TestAPlanThatMovedAwayWhileItsFirstVersionIsInFlightLeavesNoStaleRow(t *testing.T) {
	ctx := context.Background()
	w := newRacer(t)
	x := w.shift(t, "2026-12-28", "2026-12-28T08:00:00Z", "2026-12-28T16:00:00Z")
	y := w.shift(t, "2026-12-29", "2026-12-29T08:00:00Z", "2026-12-29T16:00:00Z")
	h, saved := newHolder(t), make(chan struct{})
	first := w.consumer(w.sink)
	first.Requirements = holdAfterSave{first.Requirements, saved, h.release}
	h.run(func() { _, _ = first.Execute(ctx, "p1", planOf(x, 3, 1)) })
	h.await(saved, "the first consumer saving its plan")
	second := h.run(func() { _, _ = w.consumer(w.sink).Execute(ctx, "p2", planOf(y, 2, 2)) })
	h.awaitLockWait(w.pool, second, "")
	h.free()
	h.await(second, "the second consumer ending")
	left, err := postgres.NewCoverageReader(w.pool).Get(ctx, coverage.Key{Shift: shared.ScheduledShiftId(x), Path: "PICK"})
	if err != nil {
		t.Fatal(err)
	}
	if left.Required != 0 || left.RequiredVersion != 0 {
		t.Fatalf("the shift the plan left keeps the heads of a plan that moved away: %+v", left)
	}
}

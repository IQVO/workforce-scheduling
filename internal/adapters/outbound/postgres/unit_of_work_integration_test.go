//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// insertRaw writes one pattern row through the transaction the context carries.
func insertRaw(ctx context.Context, t *testing.T, code string) {
	t.Helper()
	tx, ok := pgtx.From(ctx)
	if !ok {
		t.Fatal("the unit of work did not carry a transaction")
	}
	if _, err := tx.Exec(ctx, `INSERT INTO shift_patterns (site, code, name, zone, weekdays, start_time, end_time, crosses_midnight, status, version)
		VALUES ('WH1', $1, 'n', 'UTC', '{1}', '06:00', '14:00', false, 'ACTIVE', 1)`, code); err != nil {
		t.Fatal(err)
	}
}

func patternRows(t *testing.T, pool *pgxpool.Pool) int {
	return pgtest.Count(t, pool, "shift_patterns")
}

func TestUnitOfWorkCommitsOnNilAndKeepsOneTransactionForTheWholeUnit(t *testing.T) {
	pool := newLeakSafePool(t)
	uow := postgres.NewUnitOfWork(pool)
	err := uow.Do(context.Background(), func(ctx context.Context) error {
		insertRaw(ctx, t, "A")
		first, _ := pgtx.From(ctx)
		insertRaw(ctx, t, "B")
		if second, _ := pgtx.From(ctx); second != first {
			t.Fatal("two statements of one unit ran in different transactions")
		}
		if n := patternRows(t, pool); n != 0 {
			t.Fatalf("%d rows visible to another connection before the commit", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := patternRows(t, pool); n != 2 {
		t.Fatalf("%d rows after the commit, want 2", n)
	}
}

func TestUnitOfWorkRollsBackAndReturnsTheErrorUnchanged(t *testing.T) {
	pool := newLeakSafePool(t)
	boom := errors.New("boom")
	err := postgres.NewUnitOfWork(pool).Do(context.Background(), func(ctx context.Context) error {
		insertRaw(ctx, t, "A")
		return boom
	})
	if err != boom { // the contract is the very same error value, not a wrapper
		t.Fatalf("Do = %v, want the error fn returned, unchanged", err)
	}
	if n := patternRows(t, pool); n != 0 {
		t.Fatalf("%d rows survived the rollback", n)
	}
}

// A panic rolls the transaction back, releases its connection and goes on to the caller.
func TestUnitOfWorkRollsBackOnPanicAndRePanics(t *testing.T) {
	pool := newLeakSafePool(t)
	uow := postgres.NewUnitOfWork(pool)
	for range postgres.MaxConns + 2 { // a leaked connection would exhaust the pool
		func() {
			defer func() {
				if r := recover(); r != "boom" {
					t.Fatalf("recovered %v, want the panic of fn", r)
				}
			}()
			_ = uow.Do(context.Background(), func(ctx context.Context) error {
				insertRaw(ctx, t, "A")
				panic("boom")
			})
		}()
		if got := pool.Stat().AcquiredConns(); got != 0 {
			t.Fatalf("%d connections still held after a panic", got)
		}
	}
	if n := patternRows(t, pool); n != 0 {
		t.Fatalf("%d rows survived a panic", n)
	}
}

// A Do inside a Do joins it: the inner unit does not commit, and the outer failure takes its
// rows down.
func TestNestedUnitOfWorkJoinsTheOuterOne(t *testing.T) {
	pool := newLeakSafePool(t)
	uow := postgres.NewUnitOfWork(pool)
	boom := errors.New("boom")
	err := uow.Do(context.Background(), func(ctx context.Context) error {
		outer, _ := pgtx.From(ctx)
		if err := uow.Do(ctx, func(ctx context.Context) error {
			if inner, _ := pgtx.From(ctx); inner != outer {
				t.Fatal("the inner unit opened its own transaction")
			}
			insertRaw(ctx, t, "INNER")
			return nil
		}); err != nil {
			return err
		}
		if n := patternRows(t, pool); n != 0 {
			t.Fatalf("the inner unit committed on its own: %d rows", n)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	if n := patternRows(t, pool); n != 0 {
		t.Fatalf("%d rows survived the outer rollback", n)
	}
	if err := uow.Do(context.Background(), func(ctx context.Context) error {
		return uow.Do(ctx, func(ctx context.Context) error { insertRaw(ctx, t, "INNER"); return nil })
	}); err != nil {
		t.Fatal(err)
	}
	if n := patternRows(t, pool); n != 1 {
		t.Fatalf("%d rows after a committed nested unit, want 1", n)
	}
}

// A cancelled request still rolls its transaction back.
func TestUnitOfWorkRollsBackAfterTheContextIsCancelled(t *testing.T) {
	pool := newLeakSafePool(t)
	ctx, cancel := context.WithCancel(context.Background())
	err := postgres.NewUnitOfWork(pool).Do(ctx, func(ctx context.Context) error {
		insertRaw(ctx, t, "A")
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Do = %v", err)
	}
	if got := pool.Stat().AcquiredConns(); got != 0 {
		t.Fatalf("%d connections still held after the cancelled unit", got)
	}
	if n := patternRows(t, pool); n != 0 {
		t.Fatalf("%d rows survived", n)
	}
}

//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"net"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const (
	dayStart = "2027-01-05T08:00:00Z"
	dayEnd   = "2027-01-05T16:00:00Z"
)

func shiftRows(t *testing.T, pool *pgxpool.Pool) int {
	return pgtest.Count(t, pool, "scheduled_shifts")
}

// A swallowed database error inside a nested unit leaves the transaction aborted: the commit
// cannot succeed, and Do reports it instead of answering nil for work that was not kept.
func TestUnitOfWorkReportsAFailedCommit(t *testing.T) {
	ctx := context.Background()
	pool := newLeakSafePool(t)
	uow, shifts := watched(t, pool), postgres.NewShiftRepo(pool)
	if err := shifts.Save(ctx, declareShift(t, 1, "WH1", "B1", dayStart, dayEnd), 0); err != nil {
		t.Fatal(err)
	}
	err := uow.Do(ctx, func(ctx context.Context) error {
		if err := shifts.Save(ctx, declareShift(t, 2, "WH1", "B2", dayStart, dayEnd), 0); err != nil {
			return err
		}
		_ = uow.Do(ctx, func(ctx context.Context) error { // the natural key of the first shift: refused by the database
			return shifts.Save(ctx, declareShift(t, 3, "WH1", "B1", dayStart, dayEnd), 0)
		})
		return nil
	})
	if err == nil {
		t.Fatal("Do answered nil although its transaction could not commit")
	}
	if n := shiftRows(t, pool); n != 1 {
		t.Fatalf("%d shift rows, want only the one saved before", n)
	}
}

// Joining a unit has no savepoint: an inner function that fails or panics after a write, with an
// outer function that swallows the failure and returns nil, has its write committed with the unit.
func TestAnOuterFunctionThatSwallowsAnInnerFailureCommitsTheInnerWrites(t *testing.T) {
	ctx := context.Background()
	pool := newLeakSafePool(t)
	uow, shifts := watched(t, pool), postgres.NewShiftRepo(pool)
	boom := errors.New("boom")
	if err := uow.Do(ctx, func(ctx context.Context) error {
		_ = uow.Do(ctx, func(ctx context.Context) error {
			if err := shifts.Save(ctx, declareShift(t, 1, "WH1", "C1", dayStart, dayEnd), 0); err != nil {
				return err
			}
			return boom
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n := shiftRows(t, pool); n != 1 {
		t.Fatalf("%d shift rows after a swallowed inner error, want 1", n)
	}
	if err := uow.Do(ctx, func(ctx context.Context) error {
		func() {
			defer func() { _ = recover() }()
			_ = uow.Do(ctx, func(ctx context.Context) error {
				if err := shifts.Save(ctx, declareShift(t, 2, "WH1", "C2", dayStart, dayEnd), 0); err != nil {
					return err
				}
				panic("inner")
			})
		}()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n := shiftRows(t, pool); n != 2 {
		t.Fatalf("%d shift rows after a recovered inner panic, want 2", n)
	}
}

// After a unit ends by error, by panic or normally, no row lock it took survives: a second
// connection takes the same lock without waiting.
func TestNoRowLockSurvivesAUnitOfWork(t *testing.T) {
	ctx := context.Background()
	pool := newLeakSafePool(t)
	if _, err := pool.Exec(ctx, insertPatternSQL, patternRow(nil)); err != nil {
		t.Fatal(err)
	}
	lock := func(ctx context.Context) error {
		tx, _ := pgtx.From(ctx)
		_, err := tx.Exec(ctx, `SELECT 1 FROM shift_patterns WHERE site = 'WH1' AND code = 'S1' FOR UPDATE`)
		return err
	}
	endings := map[string]func(context.Context) error{
		"error":  func(ctx context.Context) error { _ = lock(ctx); return errors.New("boom") },
		"panic":  func(ctx context.Context) error { _ = lock(ctx); panic("boom") },
		"commit": lock,
	}
	for name, fn := range endings {
		func() {
			defer func() { _ = recover() }()
			_ = postgres.NewUnitOfWork(pool).Do(ctx, fn)
		}()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, `SELECT 1 FROM shift_patterns WHERE site = 'WH1' AND code = 'S1' FOR UPDATE NOWAIT`)
		_ = tx.Rollback(ctx)
		if err != nil {
			t.Fatalf("after a unit ending by %s the row is still locked: %v", name, err)
		}
	}
}

// stallProxy forwards TCP to a Postgres until stall is called, then swallows everything in both
// directions and keeps the connections open: a half-open connection, as after a network partition.
type stallProxy struct {
	ln      net.Listener
	stalled atomic.Bool
}

func newStallProxy(t *testing.T, target string) *stallProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &stallProxy{ln: ln}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", target)
			if err != nil {
				_ = client.Close()
				continue
			}
			t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
			go p.pipe(client, server)
			go p.pipe(server, client)
		}
	}()
	return p
}

func (p *stallProxy) pipe(from, to net.Conn) {
	buf := make([]byte, 32*1024)
	for {
		n, err := from.Read(buf)
		if n > 0 && !p.stalled.Load() {
			if _, werr := to.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (p *stallProxy) stall() { p.stalled.Store(true) }

// The rollback of a unit runs on a context that outlives the request but has a deadline: on a
// connection that no longer answers, Do still returns, with the error of the function.
func TestRollbackOnAStalledConnectionReturns(t *testing.T) {
	dsn := pgtest.URL(t)
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	proxy := newStallProxy(t, u.Host)
	u.Host = proxy.ln.Addr().String()
	pool, err := postgres.NewPool(context.Background(), u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { go pool.Close() })
	boom := errors.New("boom")
	done := make(chan error, 1)
	go func() {
		done <- postgres.NewUnitOfWork(pool).Do(context.Background(), func(ctx context.Context) error {
			tx, _ := pgtx.From(ctx)
			if _, err := tx.Exec(ctx, `SELECT 1`); err != nil {
				return err
			}
			proxy.stall()
			return boom
		})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, boom) {
			t.Fatalf("Do = %v, want the error of the function", err)
		}
	case <-time.After(postgres.RollbackTimeout + 15*time.Second):
		t.Fatalf("Do did not return %v after its rollback met a connection that no longer answers", postgres.RollbackTimeout+15*time.Second)
	}
}

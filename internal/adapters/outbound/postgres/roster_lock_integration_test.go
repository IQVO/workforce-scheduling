//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// decisionKey is the advisory key of the time off decisions, spelled out here so that a change of the key in the adapter fails
// the tests that hold it from another session.
const decisionKey = `hashtextextended('work_schedule_timeoff_decision', 0)`

// lockHolder is a transaction of another session that holds locks until it is rolled back.
type lockHolder struct {
	tx  pgx.Tx
	pid int
}

func holdLocks(t *testing.T, pool *pgxpool.Pool, statements ...string) *lockHolder {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h := &lockHolder{tx: tx}
	t.Cleanup(h.release)
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&h.pid); err != nil {
		t.Fatal(err)
	}
	for _, s := range statements {
		if _, err := tx.Exec(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h *lockHolder) release() { _ = h.tx.Rollback(context.Background()) }

// advisoryOthers counts the advisory locks of the sessions that are not the holder, granted and waited for.
func advisoryOthers(t *testing.T, pool *pgxpool.Pool, holderPid int) (granted, waiting int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE granted), count(*) FILTER (WHERE NOT granted) FROM pg_locks WHERE locktype = 'advisory' AND pid <> $1 AND pid <> pg_backend_pid()`, holderPid).Scan(&granted, &waiting); err != nil {
		t.Fatal(err)
	}
	return granted, waiting
}

// waitUntilBlocked polls the lock table, which is the only way to see another session wait, until a session waits for an
// advisory lock, and returns what the others hold then.
func waitUntilBlocked(t *testing.T, pool *pgxpool.Pool, holderPid int) (granted, waiting int) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if granted, waiting = advisoryOthers(t, pool, holderPid); waiting > 0 {
			return granted, waiting
		}
	}
	t.Fatalf("no session waited for an advisory lock in 30 seconds")
	return 0, 0
}

// LockAssociates takes the key the save of a schedule takes (ADR 0018): another session must not be able to take
// `work_schedule_associate:<id>` while LockAssociates holds it, and must be able to take one nobody locked.
func TestLockAssociatesTakesTheKeyTheScheduleSaveTakes(t *testing.T) {
	pool := pgtest.NewPool(t)
	roster := postgres.NewRosterRepo(pool)
	err := postgres.NewUnitOfWork(pool).Do(context.Background(), func(ctx context.Context) error {
		if err := roster.LockAssociates(ctx, []shared.AssociateId{"X1", "X2"}); err != nil {
			return err
		}
		for _, who := range []string{"X1", "X2"} {
			var free bool
			if err := pool.QueryRow(context.Background(), `SELECT pg_try_advisory_xact_lock(hashtextextended('work_schedule_associate:' || $1::text, 0))`, who).Scan(&free); err != nil {
				return err
			}
			if free {
				t.Errorf("another session took the schedule's lock of %s while LockAssociates held it: it is not the same key", who)
			}
		}
		var other bool
		if err := pool.QueryRow(context.Background(), `SELECT pg_try_advisory_xact_lock(hashtextextended('work_schedule_associate:' || 'X3', 0))`).Scan(&other); err != nil || !other {
			t.Errorf("an associate nobody locked is not free: %v %v", other, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// LockAssociates walks its keys in ascending order, or two writers that lock overlapping sets of different sizes could lock a
// pair in opposite orders and deadlock (on a hash aggregate the order of a 4-key set and of a 5000-key set differ for most
// pairs). Deterministic: another session holds the LARGEST key of a 200-associate set; LockAssociates then blocks on it and
// by then must already hold every other key. Out of order it blocks at a random position and holds fewer.
func TestLockAssociatesWalksTheKeysInAscendingOrder(t *testing.T) {
	ctx, pool := context.Background(), pgtest.NewPool(t)
	roster := postgres.NewRosterRepo(pool)
	var who []shared.AssociateId
	var names []string
	for i := range 200 {
		n := fmt.Sprintf("ORD-%03d", i)
		who, names = append(who, shared.AssociateId(n)), append(names, n)
	}
	var largest int64
	var distinct int
	if err := pool.QueryRow(ctx, `SELECT max(k), count(DISTINCT k) FROM (SELECT hashtextextended('work_schedule_associate:' || a, 0) AS k FROM unnest($1::text[]) a) s`, names).Scan(&largest, &distinct); err != nil {
		t.Fatal(err)
	}
	h := holdLocks(t, pool, fmt.Sprintf(`SELECT pg_advisory_xact_lock(%d)`, largest))
	done := make(chan error, 1)
	go func() {
		done <- postgres.NewUnitOfWork(pool).Do(ctx, func(ctx context.Context) error { return roster.LockAssociates(ctx, who) })
	}()
	granted, waiting := waitUntilBlocked(t, pool, h.pid)
	if waiting != 1 || granted != distinct-1 {
		t.Errorf("LockAssociates holds %d keys and waits on %d: it must hold %d (every key below the largest, taken in ascending order) and wait on the largest", granted, waiting, distinct-1)
	}
	h.release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The lock of the publications is shared and the lock of the approvals exclusive, on one key: publications hold it together,
// an approval waits for them, and a publication waits for an approval. Each is checked from another session with the try
// forms of the locks, which answer at once.
func TestThePublicationLockIsSharedAndTheApprovalLockExclusive(t *testing.T) {
	ctx, pool := context.Background(), pgtest.NewPool(t)
	roster := postgres.NewRosterRepo(pool)
	try := func(fn string) bool {
		t.Helper()
		var got bool
		if err := pool.QueryRow(ctx, `SELECT `+fn+`(`+decisionKey+`)`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	err := postgres.NewUnitOfWork(pool).Do(ctx, func(ctx context.Context) error {
		if err := roster.LockForPublication(ctx); err != nil {
			return err
		}
		if !try("pg_try_advisory_xact_lock_shared") {
			t.Error("a second publication could not take the lock while one held it: it is not shared")
		}
		if try("pg_try_advisory_xact_lock") {
			t.Error("an approval took the lock while a publication held it: it is not the same key or the publication holds it for no one")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = postgres.NewUnitOfWork(pool).Do(ctx, func(ctx context.Context) error {
		if err := roster.LockForApproval(ctx); err != nil {
			return err
		}
		if try("pg_try_advisory_xact_lock_shared") {
			t.Error("a publication took the lock while an approval held it: the approval lock is not exclusive")
		}
		if try("pg_try_advisory_xact_lock") {
			t.Error("a second approval took the lock while one held it: the approval lock is not exclusive")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !try("pg_try_advisory_xact_lock") {
		t.Error("the lock was still held after the unit of work ended")
	}
}

// A publication takes one lock whatever the roster: behind an approval it waits for the one lock of the decisions and holds no
// lock of any of the 5000 associates of its roster.
func TestAPublicationHoldsOneAdvisoryLockWhateverTheRoster(t *testing.T) {
	ctx, pool := context.Background(), pgtest.NewPool(t)
	w := newRosterWiredOn(t, pool, nil)
	ref := w.bigPublication(t, "WH1")
	h := holdLocks(t, pool, `SELECT pg_advisory_xact_lock(`+decisionKey+`)`) // an approval in flight
	done := make(chan error, 1)
	go func() { _, err := w.schedules.PublishSchedule(ctx, ref); done <- err }()
	granted, waiting := waitUntilBlocked(t, pool, h.pid)
	if granted != 0 || waiting != 1 {
		t.Errorf("a publication behind an approval holds %d advisory locks and waits on %d, want none and the one of the decisions", granted, waiting)
	}
	h.release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Publications do not wait for each other: while another session holds the lock shared, as a publication does, a publication
// goes through at once (an exclusive take would wait and the statement timeout would end it).
func TestAPublicationDoesNotWaitForAnotherPublication(t *testing.T) {
	pool := pgtest.NewPool(t)
	w := newRosterWiredOn(t, pool, nil)
	ref := w.bigPublication(t, "WH1")
	holdLocks(t, pool, `SELECT pg_advisory_xact_lock_shared(`+decisionKey+`)`)
	if _, err := w.schedules.PublishSchedule(context.Background(), ref); err != nil {
		t.Fatalf("a publication beside another one: %v", err)
	}
}

// An assignment takes the lock of its associate and nothing of the decisions: it goes through at once while an approval of
// another associate holds the lock of the decisions (ADR 0018: assign unchanged).
func TestAnAssignmentDoesNotTakeTheLockOfTheDecisions(t *testing.T) {
	pool := pgtest.NewPool(t)
	w := &racer{rosterWired: newRosterWiredOn(t, pool, nil)}
	w.profile(t, "A1")
	ref := refOf("2026-12-21", "2027-01-17")
	w.open(t, ref)
	shift := w.shift(t, "2026-12-28", "2026-12-28T08:00:00Z", "2026-12-28T16:00:00Z")
	holdLocks(t, pool, `SELECT pg_advisory_xact_lock(`+decisionKey+`)`)
	if err := w.assign(ref, "A1", shift); err != nil {
		t.Fatalf("an assignment while an approval holds the lock of the decisions: %v", err)
	}
}

// An approval takes the lock of its associate, and only then the lock of the decisions: with the decisions held by another
// session it waits for exactly one lock and holds exactly one, the associate's. The reverse order, with another approval
// or publication that holds the decisions waiting for an associate lock, is the cycle this order rules out.
func TestAnApprovalTakesTheAssociateLockBeforeTheLockOfTheDecisions(t *testing.T) {
	ctx, pool := context.Background(), pgtest.NewPool(t)
	w := newRosterWiredOn(t, pool, nil)
	req := (&racer{rosterWired: w}).requestAt(t, "A1", "2026-12-28")
	h := holdLocks(t, pool, `SELECT pg_advisory_xact_lock(`+decisionKey+`)`)
	done := make(chan error, 1)
	go func() { _, err := w.timeOff.ApproveTimeOff(ctx, req); done <- err }()
	granted, waiting := waitUntilBlocked(t, pool, h.pid)
	if granted != 1 || waiting != 1 {
		t.Errorf("an approval waiting for the decisions holds %d advisory locks and waits on %d, want its associate's and the decisions", granted, waiting)
	}
	var own bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND granted AND pid <> $1 AND pid <> pg_backend_pid() AND ((classid::bigint << 32) | objid::bigint) = hashtextextended('work_schedule_associate:A1', 0))`, h.pid).Scan(&own); err != nil || !own {
		t.Errorf("the lock the approval holds while it waits is not the one of its associate: %v %v", own, err)
	}
	h.release()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

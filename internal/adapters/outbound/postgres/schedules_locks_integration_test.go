//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// shiftUUID is the n-th canonical version 7 identifier the snapshots below use.
func shiftUUID(n int) string { return fmt.Sprintf("01900000-0000-7000-8000-%012d", n) }

func rowOf(associate string, n int, day string) schedule.AssignmentSnapshot {
	return schedule.AssignmentSnapshot{
		AssociateId: associate, ScheduledShiftId: shiftUUID(n), Date: day,
		ShiftStart: instant(day + "T08:00:00Z"), ShiftEnd: instant(day + "T16:00:00Z"),
	}
}

func instant(s string) time.Time {
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return v
}

func snapshotOf(site, from, to string, version int64, rows []schedule.AssignmentSnapshot) schedule.Snapshot {
	return schedule.Snapshot{Site: site, From: from, To: to, Status: "DRAFT", Version: version, OpenedAt: now, UpdatedAt: now, Assignments: rows}
}

// advisoryLocksHeld is how many advisory locks the transaction of ctx holds, counted by the database.
func advisoryLocksHeld(ctx context.Context, t *testing.T) int {
	t.Helper()
	tx, ok := pgtx.From(ctx)
	if !ok {
		t.Fatal("no transaction in the context")
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND pid = pg_backend_pid()`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// rosterBase is one row short of the largest roster, so that a save can add one.
const rosterBase = schedule.MaxAssignments - 1

func bigRoster(site string, n int) schedule.Snapshot {
	rows := make([]schedule.AssignmentSnapshot, n)
	for i := range rows {
		rows[i] = rowOf(fmt.Sprintf("%s-E%05d", site, i), i+1, "2026-12-22")
	}
	return snapshotOf(site, "2026-12-21", "2026-12-27", 1, rows)
}

func mustRestore(t *testing.T, s schedule.Snapshot) *schedule.WorkSchedule {
	t.Helper()
	sc, err := schedule.Restore(s)
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

// locksOfASave saves the snapshot over the expected version in a unit of work and returns how many advisory locks the
// transaction held when the save returned, counted by the database.
func locksOfASave(ctx context.Context, t *testing.T, pool *pgxpool.Pool, snap schedule.Snapshot, expected int64) int {
	t.Helper()
	repo, uow := postgres.NewScheduleRepo(pool), postgres.NewUnitOfWork(pool)
	held := -1
	if err := uow.Do(ctx, func(ctx context.Context) error {
		if err := repo.Save(ctx, mustRestore(t, snap), expected); err != nil {
			return err
		}
		held = advisoryLocksHeld(ctx, t)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return held
}

// A save locks only the associates of the rows it writes: the first save of the whole roster takes the lock of the
// site and one per associate, one row added to a roster of nearly five thousand takes one advisory lock, a version bump
// that changes no row takes none, a window that moves is a row written again (one lock) and a row removed takes none.
func TestASaveLocksOnlyTheAssociatesOfTheRowsItWrites(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	big := bigRoster("SA", rosterBase)
	added := snapshotOf("SA", "2026-12-21", "2026-12-27", 2, append(append([]schedule.AssignmentSnapshot(nil), big.Assignments...), rowOf("SA-NEW", 9000, "2026-12-23")))
	same := added
	same.Version = 3
	moved := same
	moved.Version = 4
	moved.Assignments = append([]schedule.AssignmentSnapshot(nil), same.Assignments...)
	moved.Assignments[len(moved.Assignments)-1].ShiftEnd = instant("2026-12-23T17:00:00Z")
	removed := moved
	removed.Version = 5
	removed.Assignments = moved.Assignments[:len(moved.Assignments)-1]
	for _, step := range []struct {
		snap     schedule.Snapshot
		expected int64
		locks    int
		what     string
	}{
		{big, 0, rosterBase + 1, "saves the whole roster for the first time"},
		{added, 1, 1, "adds one row"},
		{same, 2, 0, "changes no row"},
		{moved, 3, 1, "moves the window of one row"},
		{removed, 4, 0, "only removes a row"},
	} {
		if got := locksOfASave(ctx, t, pool, step.snap, step.expected); got != step.locks {
			t.Errorf("a save that %s holds %d advisory locks, want %d", step.what, got, step.locks)
		}
	}
}

// Saves that book the same twelve associates at once, each on days of its own so that no row conflicts, take their
// locks in one order: none of them is the victim of a deadlock. An order that differed from one session to the next
// would deadlock most of them.
func TestSavesOfSeveralAssociatesTakeTheirLocksInOneOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	pool := pgtest.NewPool(t)
	repo, uow := postgres.NewScheduleRepo(pool), postgres.NewUnitOfWork(pool)
	base := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	var failures atomic.Int64
	for round := range 12 {
		monday := base.AddDate(0, 0, round*7)
		from, to := monday.Format("2006-01-02"), monday.AddDate(0, 0, 6).Format("2006-01-02")
		fanOut(4, func(g int) {
			day := monday.AddDate(0, 0, g).Format("2006-01-02")
			rows := make([]schedule.AssignmentSnapshot, 12)
			for i := range rows {
				rows[i] = rowOf(fmt.Sprintf("OE%02d", i), round*100+g*12+i+1, day)
			}
			snap := snapshotOf(fmt.Sprintf("LO%02d-%d", round, g), from, to, 1, rows)
			next, err := schedule.Restore(snap)
			if err == nil {
				err = uow.Do(ctx, func(ctx context.Context) error { return repo.Save(ctx, next, 0) })
			}
			if err != nil {
				failures.Add(1)
				t.Errorf("round %d, save %d: %v (deadlock: %v)", round, g, err, strings.Contains(err.Error(), "40P01"))
			}
		})
	}
	if failures.Load() > 0 {
		t.Fatalf("%d saves failed", failures.Load())
	}
}

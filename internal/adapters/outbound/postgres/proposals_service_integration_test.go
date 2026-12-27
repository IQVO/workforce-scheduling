//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// proposalServiceOver is the proposal service over the real repositories of the pool, wired as the composition wires it.
func proposalServiceOver(pool *pgxpool.Pool) *usecases.ProposalService {
	return usecases.NewProposalService(usecases.ProposalDeps{
		Snapshot: postgres.NewSnapshotReader(pool), Reader: postgres.NewProposalReader(pool), Schedules: postgres.NewScheduleRepo(pool),
		Roster: postgres.NewRosterRepo(pool), Profiles: postgres.NewProfileRepo(pool), Rules: postgres.NewRulePolicyRepo(pool),
		Availability: availability.NoTimeOff{}, Strategy: usecases.GreedyStrategy{}, Clock: memory.NewFixedClock(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)),
	})
}

// proposalWeek is the window of the seeded schedules: the week of 2027-02-01.
func proposalWeek() usecases.ProposalCmd {
	return usecases.ProposalCmd{Site: "WH1", From: "2027-02-01", To: "2027-02-07"}
}

// The snapshot is one REPEATABLE READ, READ ONLY transaction: what another session commits after the first read is not seen by
// the second, and a write is refused by the database.
func TestTheSnapshotOfAProposalSeesOneStateAndCannotWrite(t *testing.T) {
	pool := pgtest.NewPool(t)
	snap := postgres.NewSnapshotReader(pool)
	count := func(ctx context.Context) int {
		var n int
		var q interface {
			QueryRow(context.Context, string, ...any) pgx.Row
		} = pool
		if tx, ok := pgtx.From(ctx); ok {
			q = tx
		}
		if err := q.QueryRow(ctx, `SELECT count(*) FROM work_profiles`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	var first, second int
	err := snap.ReadSnapshot(context.Background(), func(ctx context.Context) error {
		first = count(ctx)
		// another session commits a profile in the middle of the snapshot
		if _, err := pool.Exec(context.Background(), `INSERT INTO work_profiles (associate_id, home_site, employment, contracted_weekly_minutes, version, registered_at, updated_at)
			VALUES ('LATE', 'WH1', 'EMPLOYEE', 2400, 1, now(), now())`); err != nil {
			t.Fatal(err)
		}
		second = count(ctx)
		return nil
	})
	if err != nil || first != 0 || second != 0 {
		t.Fatalf("the snapshot saw %d then %d (%v), want the same state twice", first, second, err)
	}
	if got := count(context.Background()); got != 1 {
		t.Fatalf("after the snapshot the commit is there: %d", got)
	}
	err = snap.ReadSnapshot(context.Background(), func(ctx context.Context) error {
		tx, ok := pgtx.From(ctx)
		if !ok {
			t.Fatal("the snapshot carries no transaction")
		}
		_, err := tx.Exec(ctx, `DELETE FROM work_profiles`)
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "25006" {
		t.Fatalf("a write in a read only snapshot: %v", err)
	}
}

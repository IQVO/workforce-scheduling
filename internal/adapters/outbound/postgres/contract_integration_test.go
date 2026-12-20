//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
	"github.com/claudioed/workforce-scheduling/internal/testing/repocontract"
)

// recordingSink is a ports.EventSink that stores the names of the events of a unit of work in an
// events table of the same transaction, the way the outbox adapter of a later change will: the
// events commit or roll back with the rows. The table is created by the test, not by a migration.
type recordingSink struct{ pool *pgxpool.Pool }

func newRecordingSink(t *testing.T, pool *pgxpool.Pool) *recordingSink {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `CREATE TABLE recorded_events (seq BIGSERIAL PRIMARY KEY, name TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	return &recordingSink{pool: pool}
}

func (s *recordingSink) Append(ctx context.Context, events ...calendar.Event) error {
	for _, e := range events {
		var err error
		if tx, ok := pgtx.From(ctx); ok {
			_, err = tx.Exec(ctx, `INSERT INTO recorded_events (name) VALUES ($1)`, e.EventName())
		} else {
			_, err = s.pool.Exec(ctx, `INSERT INTO recorded_events (name) VALUES ($1)`, e.EventName())
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *recordingSink) names(t *testing.T) []string {
	t.Helper()
	rows, err := s.pool.Query(context.Background(), `SELECT name FROM recorded_events ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		out = append(out, name)
	}
	return out
}

var _ ports.EventSink = (*recordingSink)(nil)

// The behavioural contract the in-memory twin passes, run against a real Postgres: every case
// gets its own database cloned from the migrated template, so the concurrency cases run on real
// transactions and row locks.
func TestPostgresSatisfiesTheRepositoryContract(t *testing.T) {
	repocontract.Run(t, func(t *testing.T) repocontract.Env {
		pool := pgtest.NewPool(t)
		sink := newRecordingSink(t, pool)
		return repocontract.Env{
			Patterns: postgres.NewPatternRepo(pool), Shifts: postgres.NewShiftRepo(pool), UoW: postgres.NewUnitOfWork(pool), Events: sink,
			Recorded: sink.names,
		}
	})
}

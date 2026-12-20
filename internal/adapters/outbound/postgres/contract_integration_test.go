//go:build integration

package postgres_test

import (
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
	"github.com/claudioed/workforce-scheduling/internal/testing/repocontract"
)

// The behavioural contract the in-memory twin passes, run against a real Postgres: every case
// gets its own database cloned from the migrated template, so the concurrency cases run on real
// transactions and row locks.
func TestPostgresSatisfiesTheRepositoryContract(t *testing.T) {
	repocontract.Run(t, func(t *testing.T) repocontract.Env {
		pool := pgtest.NewPool(t)
		sink := newRecordingSink(t, pool)
		return repocontract.Env{
			Patterns: postgres.NewPatternRepo(pool), Shifts: postgres.NewShiftRepo(pool), UoW: postgres.NewUnitOfWork(pool), Events: sink,
			Recorded: func(t *testing.T) []string { return sink.names(t) },
		}
	})
}

//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

func nightPattern(t *testing.T, site shared.SiteCode) *calendar.ShiftPattern {
	t.Helper()
	p, err := calendar.NewShiftPattern(site, "S9", calendar.PatternDefinition{
		Name: "n", Zone: "UTC", Weekdays: []time.Weekday{time.Monday}, Start: shared.TimeOfDay{Hour: 6}, End: shared.TimeOfDay{Hour: 14},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A database failure on an insert is the caller's error, never a silent success: a cancelled
// request. A site Postgres text cannot hold (a NUL byte) no longer reaches the adapter: the domain
// refuses it first.
// changed because: the site code rule now refuses control characters, so the NUL site this test used
// to push to Postgres is stopped by the domain; the cancelled-context cases still reach the adapter.
func TestAnInsertThatFailsInTheDatabaseReturnsTheError(t *testing.T) {
	pool := newLeakSafePool(t)
	patterns, shifts := postgres.NewPatternRepo(pool), postgres.NewShiftRepo(pool)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := patterns.Save(cancelled, nightPattern(t, "WH1"), 0); err == nil {
		t.Fatal("a pattern insert on a cancelled context reported success")
	}
	if err := shifts.Save(cancelled, declareShift(t, 1, "WH1", "S1", "2027-01-05T08:00:00Z", "2027-01-05T16:00:00Z"), 0); err == nil {
		t.Fatal("a shift insert on a cancelled context reported success")
	}
	if _, err := calendar.NewShiftPattern("WH\x001", "S9", calendar.PatternDefinition{
		Name: "n", Zone: "UTC", Weekdays: []time.Weekday{time.Monday}, Start: shared.TimeOfDay{Hour: 6}, End: shared.TimeOfDay{Hour: 14},
	}); err == nil {
		t.Fatal("the domain accepted a site Postgres cannot store")
	}
	if n := pgtest.Count(t, pool, "shift_patterns") + pgtest.Count(t, pool, "scheduled_shifts"); n != 0 {
		t.Fatalf("%d rows exist after the failed inserts", n)
	}
}

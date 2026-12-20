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
// request, and a site the domain accepts and Postgres text cannot hold (a NUL byte).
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
	ctx := context.Background()
	if err := patterns.Save(ctx, nightPattern(t, "WH\x001"), 0); err == nil {
		t.Fatal("a pattern of a site Postgres cannot store was reported saved")
	}
	if err := shifts.Save(ctx, declareShift(t, 2, "WH\x001", "S1", "2027-01-05T08:00:00Z", "2027-01-05T16:00:00Z"), 0); err == nil {
		t.Fatal("a shift of a site Postgres cannot store was reported saved")
	}
	if n := pgtest.Count(t, pool, "shift_patterns") + pgtest.Count(t, pool, "scheduled_shifts"); n != 0 {
		t.Fatalf("%d rows exist after the failed inserts", n)
	}
}

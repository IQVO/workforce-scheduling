//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// A row the CHECK constraints let through but the aggregate refuses is ErrInvalidSnapshot naming
// the key, on every read path, and never a panic.

const corruptShiftID = "0194f3c2-7b1a-7c3e-8a5d-000000000001"

// seedNightShift stores the Sao Paulo night shift that starts at 22:00 on 2026-12-21 local time,
// 01:00 UTC on the 22nd, and returns the pool.
func seedNightShift(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := pgtest.NewPool(t)
	row := shiftRow(map[string]any{
		"start_at": "2026-12-22T01:00:00Z", "end_at": "2026-12-22T09:00:00Z", "start_offset": -10800, "end_offset": -10800,
	})
	if _, err := pool.Exec(context.Background(), insertShiftSQL, row); err != nil {
		t.Fatal(err)
	}
	if _, err := postgres.NewShiftRepo(pool).Get(context.Background(), corruptShiftID); err != nil {
		t.Fatalf("the seeded shift must restore before it is corrupted: %v", err)
	}
	return pool
}

func assertCorrupt(t *testing.T, what string, err error, key string) {
	t.Helper()
	if !errors.Is(err, calendar.ErrInvalidSnapshot) {
		t.Fatalf("%s: %v, want ErrInvalidSnapshot", what, err)
	}
	if !strings.Contains(err.Error(), key) {
		t.Fatalf("%s: %q does not name %q", what, err, key)
	}
}

// Every read path refuses the shift whose stored offset and instant no longer agree with its date.
func assertShiftReadsRefused(t *testing.T, pool *pgxpool.Pool, why string) {
	t.Helper()
	ctx := context.Background()
	repo := postgres.NewShiftRepo(pool)
	_, err := repo.Get(ctx, corruptShiftID)
	assertCorrupt(t, why+": Get", err, corruptShiftID)
	_, err = repo.GetForUpdate(ctx, corruptShiftID)
	assertCorrupt(t, why+": GetForUpdate", err, corruptShiftID)
	_, err = repo.GetByNaturalKey(ctx, "WH1", shared.LocalDate{Year: 2026, Month: 12, Day: 21}, "S1")
	assertCorrupt(t, why+": GetByNaturalKey", err, corruptShiftID)
	_, err = repo.List(ctx, repository.ShiftFilter{Site: "WH1", Limit: 10})
	assertCorrupt(t, why+": List", err, corruptShiftID)
}

func TestAShiftWhoseOffsetDisagreesWithItsDateIsAnInvalidSnapshot(t *testing.T) {
	pool := seedNightShift(t)
	// With offset 0 the start reads 01:00 on the 22nd, not the 21st the row says.
	if _, err := pool.Exec(context.Background(), `UPDATE scheduled_shifts SET start_offset_seconds = 0`); err != nil {
		t.Fatal(err)
	}
	assertShiftReadsRefused(t, pool, "start offset")
}

func TestAShiftWhoseDateDisagreesWithItsInstantIsAnInvalidSnapshot(t *testing.T) {
	pool := seedNightShift(t)
	if _, err := pool.Exec(context.Background(), `UPDATE scheduled_shifts SET shift_date = '2026-12-22'`); err != nil {
		t.Fatal(err)
	}
	_, err := postgres.NewShiftRepo(pool).Get(context.Background(), corruptShiftID)
	assertCorrupt(t, "date", err, corruptShiftID)
}

func TestAShiftWithBrokenBreaksIsAnInvalidSnapshot(t *testing.T) {
	for name, breaks := range map[string]string{
		"a break shorter than the minimum": `[{"offset_minutes":10,"minutes":1,"paid":true}]`,
		"a break that is not an object":    `[1]`,
		"a field of the wrong type":        `[{"offset_minutes":"ten","minutes":15,"paid":true}]`,
	} {
		t.Run(name, func(t *testing.T) {
			pool := seedNightShift(t)
			if _, err := pool.Exec(context.Background(), `UPDATE scheduled_shifts SET breaks = $1::jsonb`, breaks); err != nil {
				t.Fatal(err)
			}
			assertShiftReadsRefused(t, pool, name)
		})
	}
}

func TestAShiftThatIsCancelledAtVersionOneIsAnInvalidSnapshot(t *testing.T) {
	pool := seedNightShift(t)
	if _, err := pool.Exec(context.Background(), `UPDATE scheduled_shifts SET status = 'CANCELLED', cancel_reason = 'lower case', version = 2`); err != nil {
		t.Fatal(err)
	}
	assertShiftReadsRefused(t, pool, "reason code")
}

func TestAPatternThatBreaksAnInvariantIsAnInvalidSnapshot(t *testing.T) {
	for name, set := range map[string]string{
		"weekdays out of order":          `weekdays = '{3,1}'`,
		"a zone that is no zone":         `zone = 'Mars/Base'`,
		"a start equal to the end":       `end_time = start_time`,
		"a break longer than the shift":  `breaks = '[{"offset_minutes":300,"minutes":240,"paid":true}]'::jsonb`,
		"a name with surrounding blanks": `name = ' Day '`,
		"breaks that are not objects":    `breaks = '[true]'::jsonb`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			pool := pgtest.NewPool(t)
			if _, err := pool.Exec(ctx, insertPatternSQL, patternRow(nil)); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `UPDATE shift_patterns SET `+set); err != nil {
				t.Fatal(err)
			}
			repo := postgres.NewPatternRepo(pool)
			_, err := repo.Get(ctx, "WH1", "S1")
			assertCorrupt(t, "Get", err, "S1")
			_, err = repo.GetForUpdate(ctx, "WH1", "S1")
			assertCorrupt(t, "GetForUpdate", err, "S1")
			_, err = repo.ListBySite(ctx, "WH1", true)
			assertCorrupt(t, "ListBySite", err, "S1")
		})
	}
}

//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// An UPDATE writes both offset columns again: after a cancel and after a reschedule of a night shift
// across a daylight saving change, in both directions, the stored offsets are still the two
// different ones, read straight from the columns and through the repository.
func TestAnUpdateKeepsBothStoredOffsetsOfAShiftAcrossADaylightSavingChange(t *testing.T) {
	pool := newLeakSafePool(t)
	n := 0
	for _, c := range []struct {
		name, start, end   string
		wantStart, wantEnd int
	}{
		{"spring", "2027-03-27T22:00:00+00:00", "2027-03-28T06:00:00+01:00", 0, 3600},
		{"autumn", "2027-10-30T22:00:00+01:00", "2027-10-31T06:00:00+00:00", 3600, 0},
	} {
		for _, change := range []string{"cancel", "reschedule"} {
			n++
			s := declareShift(t, n, "WH1", c.name+change, c.start, c.end)
			updated := saveThenChange(t, pool, s, change)
			var gotStart, gotEnd int
			if err := pool.QueryRow(context.Background(), `SELECT start_offset_seconds, end_offset_seconds FROM scheduled_shifts WHERE id = $1::uuid`, s.Id().String()).Scan(&gotStart, &gotEnd); err != nil {
				t.Fatal(err)
			}
			if gotStart != c.wantStart || gotEnd != c.wantEnd {
				t.Fatalf("%s %s: stored offsets (%d, %d), want (%d, %d)", c.name, change, gotStart, gotEnd, c.wantStart, c.wantEnd)
			}
			got, err := postgres.NewShiftRepo(pool).Get(context.Background(), s.Id())
			if err != nil {
				t.Fatal(err)
			}
			if _, off := got.Window().End.Zone(); off != c.wantEnd || !got.Window().End.Equal(updated.Window().End) {
				t.Fatalf("%s %s: the end comes back as %v, want %v", c.name, change, got.Window().End, updated.Window().End)
			}
		}
	}
}

// saveThenChange inserts the shift, loads it, cancels it or moves it half an hour later, saves the
// update and returns the changed shift.
func saveThenChange(t *testing.T, pool *pgxpool.Pool, s *calendar.ScheduledShift, change string) *calendar.ScheduledShift {
	t.Helper()
	ctx := context.Background()
	repo := postgres.NewShiftRepo(pool)
	if err := repo.Save(ctx, s, 0); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.Get(ctx, s.Id())
	if err != nil {
		t.Fatal(err)
	}
	if change == "cancel" {
		err = loaded.Cancel(now, "SITE_CLOSED")
	} else {
		w := loaded.Window()
		err = loaded.Reschedule(now, calendar.Window{Start: w.Start.Add(30 * time.Minute), End: w.End.Add(30 * time.Minute)}, nil)
	}
	if err != nil {
		t.Fatalf("%s: %v", change, err)
	}
	if err := repo.Save(ctx, loaded, 1); err != nil {
		t.Fatal(err)
	}
	return loaded
}

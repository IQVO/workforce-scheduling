//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// Every key and name of the schedule tables that Go compares or orders is in the byte order of the "C" collation, so the
// keyset between pages and the twin agree with the database.
func TestTheScheduleColumnsAreInTheCCollation(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	conn, ctx := connect(t, dsn)
	for _, c := range []struct{ table, column string }{
		{"work_schedules", "site"}, {"work_schedule_assignments", "site"}, {"work_schedule_assignments", "associate_id"}, {"work_schedule_assignments", "intended_path"},
	} {
		var got *string
		if err := conn.QueryRow(ctx, `SELECT collation_name FROM information_schema.columns WHERE table_name = $1 AND column_name = $2`, c.table, c.column).Scan(&got); err != nil || got == nil || *got != "C" {
			t.Fatalf("%s.%s collation = %v, %v; want C", c.table, c.column, got, err)
		}
	}
}

// A writer holds the schedule with GetForUpdate inside a unit of work: a second writer's GetForUpdate of the same schedule
// waits for it (the database says so: a backend waits on a lock behind that statement), and runs the moment the first unit
// ends. The first unit is released by a sync.Once on every exit of the test, so a lock that is never taken fails the test
// at once (the second unit returns while the first still holds the row) rather than hanging it, and no pause stands for
// "the second unit has reached the lock".
func TestGetForUpdateOfAScheduleWaitsForTheWriterThatHoldsIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool := newLeakSafePool(t)
	repo := postgres.NewScheduleRepo(pool)
	uow := postgres.NewUnitOfWork(pool)
	key := schedule.ScheduleKey{Site: "WH1", From: mustDay(t, "2026-12-21"), To: mustDay(t, "2027-01-17")}
	s, err := schedule.Open(key, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := uow.Do(ctx, func(ctx context.Context) error { return repo.Save(ctx, s, 0) }); err != nil {
		t.Fatal(err)
	}
	holding, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	free := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(free)
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	go func() {
		firstDone <- uow.Do(ctx, func(ctx context.Context) error {
			defer free()
			_, err := repo.GetForUpdate(ctx, key)
			close(holding)
			if err != nil {
				return err
			}
			<-release
			return nil
		})
	}()
	<-holding
	go func() {
		secondDone <- uow.Do(ctx, func(ctx context.Context) error {
			_, err := repo.GetForUpdate(ctx, key)
			return err
		})
	}()
	if !waitForLockWaiter(ctx, t, pool, "%FROM work_schedules%FOR UPDATE%", secondDone) {
		t.Fatal("the second writer returned while the first held the schedule: the row is not locked")
	}
	free()
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}
}

func mustDay(t *testing.T, s string) shared.LocalDate {
	t.Helper()
	d, err := shared.ParseLocalDate(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

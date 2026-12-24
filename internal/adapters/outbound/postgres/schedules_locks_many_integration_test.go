//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// addOneRowAndHold adds one assignment to the stored roster of the site, saves it, reports on held that the save
// returned (nil) or failed, and keeps the transaction open until release is closed.
func addOneRowAndHold(ctx context.Context, uow *postgres.UnitOfWork, repo *postgres.ScheduleRepo, key schedule.ScheduleKey, held chan<- error, release <-chan struct{}) {
	err := uow.Do(ctx, func(ctx context.Context) error {
		sc, err := repo.GetForUpdate(ctx, key)
		if err != nil {
			return err
		}
		snap := sc.Snapshot()
		snap.Version++
		snap.Assignments = append(snap.Assignments, rowOf(string(key.Site)+"-NEW", 9000, "2026-12-23"))
		next, err := schedule.Restore(snap)
		if err != nil {
			return err
		}
		if err := repo.Save(ctx, next, int64(sc.Version())); err != nil {
			return err
		}
		held <- nil
		<-release
		return nil
	})
	if err != nil {
		held <- err
	}
}

// Many rosters of nearly five thousand associates are open at once, each about to add one row: they all fit in the
// lock table of the cluster, which every service that uses it shares (64 locks per connection, 100 connections by
// default). Every row of every roster taking a lock would hold 45000 of the 6400 slots.
func TestManyOpenSavesOfBigRostersDoNotExhaustTheLockTable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	pool := pgtest.NewPool(t)
	repo, uow := postgres.NewScheduleRepo(pool), postgres.NewUnitOfWork(pool)
	const sites = postgres.MaxConns - 1 // one connection is left to the test
	for k := range sites {
		if err := uow.Do(ctx, func(ctx context.Context) error {
			return repo.Save(ctx, mustRestore(t, bigRoster(fmt.Sprintf("SX%02d", k), rosterBase)), 0)
		}); err != nil {
			t.Fatal(err)
		}
	}
	from, to := mustDay(t, "2026-12-21"), mustDay(t, "2026-12-27")
	release := make(chan struct{})
	var releaseOnce sync.Once
	free := func() { releaseOnce.Do(func() { close(release) }) }
	held := make(chan error, sites)
	var wg sync.WaitGroup
	// one cleanup, in this order: the holders are freed, then waited for (cleanups run last first, so two would wait first)
	t.Cleanup(func() { free(); wg.Wait() })
	for k := range sites {
		wg.Add(1)
		go func() {
			defer wg.Done()
			addOneRowAndHold(ctx, uow, repo, schedule.ScheduleKey{Site: shared.SiteCode(fmt.Sprintf("SX%02d", k)), From: from, To: to}, held, release)
		}()
	}
	failed := 0
	for range sites {
		select {
		case err := <-held:
			if err != nil {
				failed++
				t.Errorf("a save of a big roster failed while others were open: %v", err)
			}
		case <-ctx.Done():
			t.Fatal("the saves did not all reach the point where they hold their locks")
		}
	}
	free()
	wg.Wait()
	if failed > 0 {
		t.Fatalf("%d of %d saves failed", failed, sites)
	}
}

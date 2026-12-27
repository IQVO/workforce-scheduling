//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// Two sessions lock the same 60 open offers by keys given in opposite orders. The rows are locked in the order of their keys and not
// in the order the caller names them, so no cycle can form; a lock taken key by key in the caller's order would make the two
// sessions wait for each other and the database answer 40P01. The rounds are a count of tries, not a bound on time.
func TestLockOpenTakesTheRowsInKeyOrderWhateverTheOrderOfTheKeys(t *testing.T) {
	pool := pgtest.NewPool(t)
	ctx := context.Background()
	const n = 60
	if _, err := pool.Exec(ctx, `INSERT INTO flex_offers (id, site, scheduled_shift_id, path_id, kind, heads_offered, heads_accepted, opens_at, closes_at, reason_code, state, close_reason, version, opened_at, closed_at, updated_at)
		SELECT ('0194f3c2-7b1a-7c3e-8a5f-' || lpad(to_hex(g), 12, '0'))::uuid, 'WH1', ('0194f3c2-7b1a-7c3e-8a5d-' || lpad(to_hex(g), 12, '0'))::uuid, 'PICK', 'VET', 2, 0, timestamptz '2027-01-01', timestamptz '2027-01-02', 'UNDERSTAFFED', 'OPEN', NULL, 1,
		       timestamptz '2026-12-01', NULL, timestamptz '2026-12-01' FROM generate_series(1, $1) g`, n); err != nil {
		t.Fatal(err)
	}
	var keys []flex.Key
	for g := 1; g <= n; g++ {
		keys = append(keys, flex.Key{Shift: shared.ScheduledShiftId(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5d-%012x", g)), Path: "PICK"})
	}
	repo, uow := postgres.NewFlexOfferRepo(pool), postgres.NewUnitOfWork(pool)
	reversed := slices.Clone(keys)
	slices.Reverse(reversed)
	for round := 0; round < 400; round++ {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		start := make(chan struct{})
		for i, ks := range [][]flex.Key{keys, reversed} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs[i] = uow.Do(ctx, func(ctx context.Context) error {
					got, err := repo.LockOpen(ctx, ks)
					if err == nil && len(got) != n {
						err = fmt.Errorf("locked %d offers, want %d", len(got), n)
					}
					return err
				})
			}()
		}
		close(start)
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("round %d: %v (40P01=%v)", round, err, strings.Contains(err.Error(), "40P01"))
			}
		}
	}
}

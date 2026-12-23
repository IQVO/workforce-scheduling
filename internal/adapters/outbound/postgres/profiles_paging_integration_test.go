//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// manyIds returns 3000 distinct associate ids that a default collation orders differently from bytes:
// upper and lower case, digits, two-byte and three-byte runes, and ids that are prefixes of each other.
func manyIds() []string {
	var ids []string
	for i := range 500 {
		for _, prefix := range []string{"a", "A", "é", "É", "日", "z"} {
			ids = append(ids, fmt.Sprintf("%s-%04d", prefix, i))
		}
	}
	return ids
}

// A keyset listing over 3000 ids walks them in the byte order of Go, page after page, whatever the
// page size: no id is skipped, repeated or out of place at a page boundary, with the repository
// directly and through the use case's opaque cursor.
func TestKeysetPagingOver3000IdsFollowsByteOrder(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	ids := manyIds()
	if _, err := pool.Exec(ctx, `INSERT INTO work_profiles (associate_id, home_site, employment, contracted_weekly_minutes, version, registered_at, updated_at)
		SELECT unnest($1::text[]), 'WH1', 'EMPLOYEE', 2400, 1, '2026-12-01T12:00:00Z', '2026-12-01T12:00:00Z'`, ids); err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(ids)
	slices.Sort(want) // Go compares strings bytewise
	repo := postgres.NewProfileRepo(pool)
	for _, size := range []int{1, 7, 250, 3000, 5000} {
		if got := walkRepo(t, repo, size); !slices.Equal(got, want) {
			t.Fatalf("page size %d: the listing is not the byte order of the ids; first difference at %d", size, firstDifference(got, want))
		}
	}
	if got := walkCursor(t, newProfileServiceOn(t, pool), 500); !slices.Equal(got, want) {
		t.Fatalf("through the cursor: first difference at %d", firstDifference(got, want))
	}
}

// walkRepo lists every profile by the keyset of the repository, size rows at a time.
func walkRepo(t *testing.T, repo *postgres.ProfileRepo, size int) []string {
	t.Helper()
	var got []string
	var after shared.AssociateId
	for range 5001 {
		rows, err := repo.List(context.Background(), repository.ProfileFilter{After: after, Limit: size})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range rows {
			got = append(got, p.AssociateId().String())
		}
		if len(rows) < size {
			return got
		}
		after = rows[len(rows)-1].AssociateId()
	}
	t.Fatal("the listing does not end")
	return nil
}

// walkCursor lists every profile through the use case and its opaque cursor.
func walkCursor(t *testing.T, svc *usecases.ProfileService, size int) []string {
	t.Helper()
	var got []string
	for cursor := ""; ; {
		page, err := svc.ListProfiles(context.Background(), usecases.ProfileQuery{Limit: size, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range page.Items {
			got = append(got, v.AssociateId)
		}
		if page.NextCursor == "" {
			return got
		}
		cursor = page.NextCursor
	}
}

func firstDifference(a, b []string) int {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}

func newProfileServiceOn(t *testing.T, pool *pgxpool.Pool) *usecases.ProfileService {
	t.Helper()
	return usecases.NewProfileService(usecases.ProfileDeps{
		Profiles: postgres.NewProfileRepo(pool), UoW: postgres.NewUnitOfWork(pool), Clock: memory.NewFixedClock(now), Events: newRecordingSink(t, pool),
	})
}

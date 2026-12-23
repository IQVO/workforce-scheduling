//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// A row the CHECK constraints let through but the aggregate refuses is ErrInvalidSnapshot naming the
// associate, on every read path, and never a panic.

func assertCorruptProfile(t *testing.T, what string, err error, key string) {
	t.Helper()
	if !errors.Is(err, profile.ErrInvalidSnapshot) {
		t.Fatalf("%s: %v, want ErrInvalidSnapshot", what, err)
	}
	if !strings.Contains(err.Error(), key) {
		t.Fatalf("%s: %q does not name %q", what, err, key)
	}
}

// seedProfile stores a valid profile of A-1 with one qualification, checks that it restores, and
// returns the pool.
func seedProfile(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	if _, err := pool.Exec(ctx, insertProfileSQL, profileRow(nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, insertQualificationSQL, qualificationRow(nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := postgres.NewProfileRepo(pool).Get(ctx, "A-1"); err != nil {
		t.Fatalf("the seeded profile must restore before it is corrupted: %v", err)
	}
	return pool
}

// assertEveryReadRefused checks the three read paths against the stored key of the corrupt row.
func assertEveryReadRefused(t *testing.T, pool *pgxpool.Pool, why string, key shared.AssociateId) {
	t.Helper()
	ctx := context.Background()
	repo := postgres.NewProfileRepo(pool)
	if key.Valid() { // a key the repository refuses to look up is reached by the listing only
		_, err := repo.Get(ctx, key)
		assertCorruptProfile(t, why+": Get", err, key.String())
		_, err = repo.GetForUpdate(ctx, key)
		assertCorruptProfile(t, why+": GetForUpdate", err, key.String())
	}
	_, err := repo.List(ctx, repository.ProfileFilter{Limit: 10})
	assertCorruptProfile(t, why+": List", err, "A-1")
}

// Raw SQL can store what the aggregate refuses: blanks around a site or a name, a control character in
// either, an id with a trailing blank.
func TestAProfileThatBreaksAnInvariantTheChecksDoNotCoverIsAnInvalidSnapshot(t *testing.T) {
	for _, c := range []struct {
		name, set string
		key       shared.AssociateId
	}{
		{"a site with a control character", `UPDATE work_profiles SET home_site = E'W\tH1'`, "A-1"},
		{"a site with surrounding blanks", `UPDATE work_profiles SET home_site = ' WH1'`, "A-1"},
		{"a qualification name with a tab", `UPDATE work_profile_qualifications SET name = E'pi\tck'`, "A-1"},
		{"a qualification name with blanks", `UPDATE work_profile_qualifications SET name = 'pick '`, "A-1"},
		{"an id with a trailing blank", `SET session_replication_role = replica; UPDATE work_profiles SET associate_id = 'A-1 '`, "A-1 "},
	} {
		t.Run(c.name, func(t *testing.T) {
			pool := seedProfile(t)
			if _, err := pool.Exec(context.Background(), c.set); err != nil {
				t.Fatal(err)
			}
			assertEveryReadRefused(t, pool, c.name, c.key)
		})
	}
}

// A profile that holds more than the 64 qualifications the aggregate allows is refused on read.
func TestAProfileWithMoreThan64QualificationsIsAnInvalidSnapshot(t *testing.T) {
	ctx := context.Background()
	pool := seedProfile(t)
	for i := range 64 { // the seed holds one, so this makes 65
		if _, err := pool.Exec(ctx, insertQualificationSQL, qualificationRow(pgx.NamedArgs{"name": fmt.Sprintf("q%02d", i)})); err != nil {
			t.Fatal(err)
		}
	}
	assertEveryReadRefused(t, pool, "65 qualifications", "A-1")
}

// An id the column can never hold is a miss, not a database error.
func TestAnIdNoRowCanHoldIsAMiss(t *testing.T) {
	ctx := context.Background()
	repo := postgres.NewProfileRepo(pgtest.NewPool(t))
	for name, id := range map[string]shared.AssociateId{
		"a NUL byte": "a\x00b", "invalid UTF-8": "a\xffb", "empty": "", "65 bytes": shared.AssociateId(strings.Repeat("a", 65)), "a control character": "a\tb",
	} {
		if _, err := repo.Get(ctx, id); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("%s: Get = %v, want ErrNotFound", name, err)
		}
		if _, err := repo.GetForUpdate(ctx, id); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("%s: GetForUpdate = %v, want ErrNotFound", name, err)
		}
	}
}

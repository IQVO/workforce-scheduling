//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// A profile restored with qualifications and saved as a first insert comes back with all of them.
func TestAnInsertKeepsTheQualificationsOfTheAggregate(t *testing.T) {
	ctx := context.Background()
	repo := postgres.NewProfileRepo(pgtest.NewPool(t))
	p, err := profile.Restore(profile.Snapshot{
		AssociateId: "I-1", HomeSite: "WH1", Employment: "EMPLOYEE", ContractedWeeklyMinutes: 60, Version: 3,
		Qualifications: []profile.QualificationSnapshot{{Name: "pick", ValidFrom: "2026-12-01"}, {Name: "pack", ValidFrom: "2026-12-01", ValidUntil: "2027-01-01"}},
		RegisteredAt:   now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, p, 0); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, "I-1")
	if err != nil || len(got.Qualifications()) != 2 {
		t.Fatalf("stored %d qualifications, %v; want 2", len(got.Qualifications()), err)
	}
}

// The instants come back in UTC whatever the zone of the process is (TestMain makes it +05:30), so a caller
// that formats them never leaks an offset: pgx reads a timestamptz in time.Local.
func TestInstantsComeBackInUTC(t *testing.T) {
	if time.Local != processZone {
		t.Fatalf("time.Local = %v: TestMain sets the zone of the package, and this test proves nothing in UTC", time.Local)
	}
	ctx := context.Background()
	repo := postgres.NewProfileRepo(pgtest.Open(t, withSession(t, pgtest.URL(t))))
	p, err := profile.Register(now, "U-1", profile.Contract{HomeSite: "WH1", Employment: profile.Employee, WeeklyMinutes: 60})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, p, 0); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, "U-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.RegisteredAt().Location() != time.UTC || got.UpdatedAt().Location() != time.UTC {
		t.Fatalf("instants in %v and %v, want UTC", got.RegisteredAt().Location(), got.UpdatedAt().Location())
	}
	if !got.RegisteredAt().Equal(now) {
		t.Fatalf("registered_at = %v want %v", got.RegisteredAt(), now)
	}
}

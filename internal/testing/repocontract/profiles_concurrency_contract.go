package repocontract

import (
	"context"
	"fmt"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Writers racing to insert one associate: exactly one wins, the rest are refused with
// ErrProfileExists, and one row remains.
func profileConcurrentSameId(t *testing.T, e Env) {
	ctx := context.Background()
	candidates := make([]*profile.WorkProfile, writers)
	for i := range candidates {
		p, err := profile.Register(created, profileAssociate(1), profile.Contract{HomeSite: "WH1", Employment: profile.Employee, WeeklyMinutes: 60 + i})
		must(t, err)
		candidates[i] = p
	}
	errs := race(writers, func(i int) error {
		return e.UoW.Do(ctx, func(ctx context.Context) error { return e.Profiles.Save(ctx, candidates[i], 0) })
	})
	if won := countWinners(t, errs, profile.ErrProfileExists); won != 1 {
		t.Fatalf("%d writers won, want exactly 1", won)
	}
}

// Writers that all loaded version 1 and then save: one wins, the others get ErrConcurrentUpdate.
func profileConcurrentStale(t *testing.T, e Env) {
	ctx := context.Background()
	saveProfile(t, e, newProfile(t, profileAssociate(1), "WH1", ""))
	loaded := make([]*profile.WorkProfile, writers)
	for i := range loaded {
		p, err := e.Profiles.Get(ctx, profileAssociate(1))
		must(t, err)
		grantQualification(t, p, fmt.Sprintf("Q%02d", i), "2026-12-01", "")
		loaded[i] = p
	}
	errs := race(writers, func(i int) error { return e.Profiles.Save(ctx, loaded[i], 1) })
	if won := countWinners(t, errs, profile.ErrConcurrentUpdate); won != 1 {
		t.Fatalf("%d writers won, want exactly 1", won)
	}
	if got, err := e.Profiles.Get(ctx, profileAssociate(1)); err != nil || got.Version() != 2 || len(got.Qualifications()) != 1 {
		t.Fatalf("stored profile = %+v, %v; want version 2 with one qualification", got, err)
	}
}

// Writers that load the profile with GetForUpdate inside a unit of work are serialised: none is
// refused and each sees what the one before it saved.
func profileConcurrentLocked(t *testing.T, e Env) {
	ctx := context.Background()
	saveProfile(t, e, newProfile(t, profileAssociate(1), "WH1", ""))
	const n = 6
	errs := race(n, func(i int) error {
		return e.UoW.Do(ctx, func(ctx context.Context) error {
			p, err := e.Profiles.GetForUpdate(ctx, profileAssociate(1))
			if err != nil {
				return err
			}
			loaded := int64(p.Version())
			if err := p.GrantQualification(created, localDate(t, "2026-12-01"), profile.Qualification{
				Name: shared.QualificationName(fmt.Sprintf("Q%02d", i)), ValidFrom: localDate(t, "2026-12-01"),
			}); err != nil {
				return err
			}
			return e.Profiles.Save(ctx, p, loaded)
		})
	})
	for _, err := range errs {
		if err != nil {
			t.Fatalf("a locked update was refused: %v", err)
		}
	}
	if got, err := e.Profiles.Get(ctx, profileAssociate(1)); err != nil || got.Version() != n+1 || len(got.Qualifications()) != n {
		t.Fatalf("final profile = %+v, %v; want version %d with %d qualifications", got, err, n+1, n)
	}
}

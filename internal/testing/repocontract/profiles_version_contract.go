package repocontract

import (
	"context"
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
)

// An update applies only over the version the caller loaded: a stale loser and a profile that was
// never stored are ErrConcurrentUpdate, none changes the stored row, and a profile that took two
// commands since it was loaded is saved over the version it loaded (not over its own minus one).
func profileVersionGuard(t *testing.T, e Env) {
	ctx := context.Background()
	saveProfile(t, e, newProfile(t, profileAssociate(1), "WH1", ""))
	first, err := e.Profiles.GetForUpdate(ctx, profileAssociate(1))
	must(t, err)
	second, err := e.Profiles.GetForUpdate(ctx, profileAssociate(1))
	must(t, err)
	grantQualification(t, first, "Forklift", "2026-12-01", "")
	must(t, e.Profiles.Save(ctx, first, 1))
	grantQualification(t, second, "Reach", "2026-12-01", "")
	if err := e.Profiles.Save(ctx, second, 1); !errors.Is(err, profile.ErrConcurrentUpdate) {
		t.Fatalf("a stale update: %v", err)
	}
	ghost := newProfile(t, profileAssociate(2), "WH1", "")
	grantQualification(t, ghost, "Forklift", "2026-12-01", "")
	if err := e.Profiles.Save(ctx, ghost, 1); !errors.Is(err, profile.ErrConcurrentUpdate) {
		t.Fatalf("an update of a profile that was never stored: %v", err)
	}
	if _, err := e.Profiles.Get(ctx, profileAssociate(2)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a refused update stored the profile: %v", err)
	}
	if err := e.Profiles.Save(ctx, first, 3); !errors.Is(err, profile.ErrConcurrentUpdate) {
		t.Fatalf("an update over a version that was never stored: %v", err)
	}
	stored, err := e.Profiles.Get(ctx, profileAssociate(1))
	must(t, err)
	if stored.Version() != 2 || len(stored.Qualifications()) != 1 || stored.Qualifications()[0].Name != "Forklift" {
		t.Fatalf("a refused update changed the stored profile: %+v", stored.Snapshot())
	}
}

// Two commands over the loaded version are one save: the stored version is the aggregate's, two
// ahead of the one it was loaded at.
func profileTwoCommandsOverTheLoadedVersion(t *testing.T, e Env) {
	ctx := context.Background()
	saveProfile(t, e, newProfile(t, profileAssociate(1), "WH1", ""))
	p, err := e.Profiles.GetForUpdate(ctx, profileAssociate(1))
	must(t, err)
	grantQualification(t, p, "One", "2026-12-01", "")
	grantQualification(t, p, "Two", "2026-12-01", "")
	must(t, e.Profiles.Save(ctx, p, 1))
	got, err := e.Profiles.Get(ctx, profileAssociate(1))
	must(t, err)
	if diff := profileDiff(got, p); diff != "" || got.Version() != 3 {
		t.Fatalf("stored profile differs (version %d): %s", got.Version(), diff)
	}
}

// A profile that took two commands since it was loaded is refused over a row another writer moved by
// exactly one version: its own version minus one equals the stored one, and the other writer's
// change must not be lost.
func profileLostUpdate(t *testing.T, e Env) {
	ctx := context.Background()
	saveProfile(t, e, newProfile(t, profileAssociate(1), "WH1", ""))
	slow, err := e.Profiles.Get(ctx, profileAssociate(1))
	must(t, err)
	fast, err := e.Profiles.Get(ctx, profileAssociate(1))
	must(t, err)
	grantQualification(t, fast, "FromFast", "2026-12-01", "")
	must(t, e.Profiles.Save(ctx, fast, 1))
	grantQualification(t, slow, "S1", "2026-12-01", "")
	grantQualification(t, slow, "S2", "2026-12-01", "")
	if err := e.Profiles.Save(ctx, slow, 1); !errors.Is(err, profile.ErrConcurrentUpdate) {
		t.Fatalf("a two-command profile over a row another writer moved: %v", err)
	}
	got, err := e.Profiles.Get(ctx, profileAssociate(1))
	must(t, err)
	if got.Version() != 2 || len(got.Qualifications()) != 1 || got.Qualifications()[0].Name != "FromFast" {
		t.Fatalf("the other writer's change was lost: %+v", got.Snapshot())
	}
}

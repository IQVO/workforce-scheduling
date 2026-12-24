package repocontract

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// RunProfileRepoContract runs the contract of ports.ProfileRepo against fresh implementations. Run
// calls it, so every adapter of the port passes it.
func RunProfileRepoContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"profile-miss": profileMiss, "profile-round-trip": profileRoundTrip, "profile-duplicate-insert": profileDuplicateInsert,
		"profile-version-guard": profileVersionGuard, "profile-two-commands-over-the-loaded-version": profileTwoCommandsOverTheLoadedVersion,
		"profile-lost-update": profileLostUpdate, "profile-list-carries-every-qualification": profileListCarriesEveryQualification,
		"profile-keys-at-the-limit": profileKeysAtTheLimit, "profile-instants-keep-microseconds": profileInstantsKeepMicroseconds,
		"profile-unicode-spellings-are-distinct": profileUnicodeSpellingsAreDistinct, "profile-changes-persist": profileChangesPersist,
		"profile-64-qualifications": profileMaxQualifications, "profile-ids-compare-exactly": profileIdsCompareExactly,
		"profile-paging": profilePaging, "profile-paging-boundary": profilePagingBoundary,
		"profile-paging-with-inserts": profilePagingWithInserts, "profile-filters": profileFilters,
		"profile-qualified-window-edges": profileQualifiedWindowEdges, "profile-qualified-name-exact": profileQualifiedNameExact,
		"profile-invalid-filters": profileInvalidFilters, "profile-unit-of-work-rollback": profileRollback,
		"profile-concurrent-same-id": profileConcurrentSameId, "profile-concurrent-stale-updates": profileConcurrentStale,
		"profile-concurrent-locked-updates": profileConcurrentLocked, "profile-insert-keeps-qualifications": profileInsertKeepsQualifications,
		"profile-get-many": profileGetMany,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

// profileAssociate is the associate id of the n-th profile of the suite.
func profileAssociate(n int) shared.AssociateId {
	return shared.AssociateId(fmt.Sprintf("assoc-%03d", n))
}

// newProfile registers the profile of an associate at a site, an employee unless engaged is set.
func newProfile(t *testing.T, id shared.AssociateId, siteCode shared.SiteCode, engaged string) *profile.WorkProfile {
	t.Helper()
	c := profile.Contract{HomeSite: siteCode, Employment: profile.Employee, WeeklyMinutes: 2400}
	if engaged != "" {
		c = profile.Contract{HomeSite: siteCode, Employment: profile.Agency, EngagementEndsOn: localDate(t, engaged)}
	}
	p, err := profile.Register(created, id, c)
	must(t, err)
	return p
}

// grantQualification grants a qualification as of the day the suite's profiles are created; until
// "" means it does not expire.
func grantQualification(t *testing.T, p *profile.WorkProfile, name, from, until string) {
	t.Helper()
	q := profile.Qualification{Name: shared.QualificationName(name), ValidFrom: localDate(t, from)}
	if until != "" {
		q.ValidUntil = localDate(t, until)
	}
	must(t, p.GrantQualification(created, localDate(t, "2026-12-01"), q))
}

// saveProfile inserts the profile: the expected version of an insert is 0.
func saveProfile(t *testing.T, e Env, p *profile.WorkProfile) {
	t.Helper()
	must(t, e.Profiles.Save(context.Background(), p, 0))
}

// grantAndSave grants a qualification to a profile the store holds at its current version and saves
// it over that version, as a use case does.
func grantAndSave(t *testing.T, e Env, p *profile.WorkProfile, name, from, until string) {
	t.Helper()
	loaded := int64(p.Version())
	grantQualification(t, p, name, from, until)
	must(t, e.Profiles.Save(context.Background(), p, loaded))
}

// profileDiff describes how two profiles differ, "" when they are the same profile. The instants are
// compared as instants: a store that keeps UTC loses the zone, not the moment.
func profileDiff(got, want *profile.WorkProfile) string {
	g, w := got.Snapshot(), want.Snapshot()
	if !g.RegisteredAt.Equal(w.RegisteredAt) || !g.UpdatedAt.Equal(w.UpdatedAt) {
		return fmt.Sprintf("instants %v %v vs %v %v", g.RegisteredAt, g.UpdatedAt, w.RegisteredAt, w.UpdatedAt)
	}
	g.RegisteredAt, g.UpdatedAt, w.RegisteredAt, w.UpdatedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	if !reflect.DeepEqual(g, w) {
		return fmt.Sprintf("%+v vs %+v", g, w)
	}
	return ""
}

func profileMiss(t *testing.T, e Env) {
	ctx := context.Background()
	if _, err := e.Profiles.Get(ctx, profileAssociate(1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get of a missing profile: %v", err)
	}
	if _, err := e.Profiles.GetForUpdate(ctx, profileAssociate(1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("GetForUpdate of a missing profile: %v", err)
	}
}

// A saved profile comes back whole: contract, end date, every qualification with its window, both
// instants, nothing pending. The registration time carries a zone offset the store may drop.
func profileRoundTrip(t *testing.T, e Env) {
	ctx := context.Background()
	local := time.FixedZone("", 5*3600+1800)
	agency, err := profile.Register(created.In(local), profileAssociate(1), profile.Contract{
		HomeSite: "WH1", Employment: profile.Agency, WeeklyMinutes: 4200, EngagementEndsOn: localDate(t, "2027-03-31"),
	})
	must(t, err)
	saveProfile(t, e, agency)
	grantAndSave(t, e, agency, "Forklift", "2026-12-01", "")
	grantAndSave(t, e, agency, "reach-truck", "2026-12-05", "2027-01-31")
	grantAndSave(t, e, agency, "Zeta é", "2026-12-24", "2026-12-24")
	employee := newProfile(t, profileAssociate(2), "WH2", "")
	saveProfile(t, e, employee)
	for _, p := range []*profile.WorkProfile{agency, employee} {
		byGet, err := e.Profiles.Get(ctx, p.AssociateId())
		must(t, err)
		locked, err := e.Profiles.GetForUpdate(ctx, p.AssociateId())
		must(t, err)
		for _, got := range []*profile.WorkProfile{byGet, locked} {
			if diff := profileDiff(got, p); diff != "" {
				t.Fatalf("stored profile differs: %s", diff)
			}
			if pending := got.PullEvents(); len(pending) != 0 {
				t.Fatalf("a loaded profile carries %d pending events", len(pending))
			}
		}
	}
}

// A profile that already holds qualifications and is saved as a first insert comes back with all of them: the
// insert writes the qualification rows too, not only the profile row (an import would do this).
func profileInsertKeepsQualifications(t *testing.T, e Env) {
	ctx := context.Background()
	p, err := profile.Restore(profile.Snapshot{
		AssociateId: string(profileAssociate(7)), HomeSite: "WH1", Employment: "EMPLOYEE", ContractedWeeklyMinutes: 60, Version: 3,
		Qualifications: []profile.QualificationSnapshot{
			{Name: "pick", ValidFrom: "2026-12-01"}, {Name: "pack", ValidFrom: "2026-12-01", ValidUntil: "2027-01-01"},
		},
		RegisteredAt: created, UpdatedAt: created,
	})
	must(t, err)
	saveProfile(t, e, p)
	for name, load := range map[string]func(context.Context, shared.AssociateId) (*profile.WorkProfile, error){"Get": e.Profiles.Get, "GetForUpdate": e.Profiles.GetForUpdate} {
		got, err := load(ctx, profileAssociate(7))
		must(t, err)
		if diff := profileDiff(got, p); diff != "" || len(got.Qualifications()) != 2 {
			t.Fatalf("%s after an insert of a profile with two qualifications: %d stored, %s", name, len(got.Qualifications()), diff)
		}
	}
}

// A second insert of an associate never overwrites; the refusal is ErrProfileExists.
func profileDuplicateInsert(t *testing.T, e Env) {
	ctx := context.Background()
	first := newProfile(t, profileAssociate(1), "WH1", "")
	saveProfile(t, e, first)
	other := newProfile(t, profileAssociate(1), "WH9", "2027-01-01")
	if err := e.Profiles.Save(ctx, other, 0); !errors.Is(err, profile.ErrProfileExists) {
		t.Fatalf("a second insert of the same associate: %v", err)
	}
	if err := e.Profiles.Save(ctx, first, 0); !errors.Is(err, profile.ErrProfileExists) {
		t.Fatalf("an insert of the stored profile again: %v", err)
	}
	kept, err := e.Profiles.Get(ctx, profileAssociate(1))
	must(t, err)
	if diff := profileDiff(kept, first); diff != "" {
		t.Fatalf("a refused insert changed the stored profile: %s", diff)
	}
}

// Every kind of change reaches the store: a renewal replaces the window, a revoke removes the
// name, a contract change replaces the four fields.
func profileChangesPersist(t *testing.T, e Env) {
	ctx := context.Background()
	p := newProfile(t, profileAssociate(1), "WH1", "")
	saveProfile(t, e, p)
	grantAndSave(t, e, p, "Forklift", "2026-12-01", "2026-12-31")
	grantAndSave(t, e, p, "Reach", "2026-12-01", "")
	steps := []func(*profile.WorkProfile){
		func(p *profile.WorkProfile) { grantQualification(t, p, "Forklift", "2026-12-02", "2027-06-30") },
		func(p *profile.WorkProfile) { must(t, p.RevokeQualification(created, "Reach")) },
		func(p *profile.WorkProfile) {
			must(t, p.ChangeContract(created.Add(time.Hour), profile.Contract{HomeSite: "WH2", Employment: profile.Agency, WeeklyMinutes: 600, EngagementEndsOn: localDate(t, "2027-02-01")}))
		},
	}
	for n, step := range steps {
		loaded, err := e.Profiles.GetForUpdate(ctx, profileAssociate(1))
		must(t, err)
		before := int64(loaded.Version())
		step(loaded)
		must(t, e.Profiles.Save(ctx, loaded, before))
		got, err := e.Profiles.Get(ctx, profileAssociate(1))
		must(t, err)
		if diff := profileDiff(got, loaded); diff != "" {
			t.Fatalf("step %d was not stored as saved: %s", n, diff)
		}
		if got.Version() != shared.Version(4+n) {
			t.Fatalf("step %d: version %d", n, got.Version())
		}
	}
}

// A profile with 64 qualifications, the most it can hold, goes in and comes out whole.
func profileMaxQualifications(t *testing.T, e Env) {
	p := newProfile(t, profileAssociate(1), "WH1", "")
	saveProfile(t, e, p)
	for i := range profile.MaxQualifications {
		until := ""
		if i%2 == 1 {
			until = "2027-12-31"
		}
		grantAndSave(t, e, p, fmt.Sprintf("Q%02d", i), "2026-12-01", until)
	}
	got, err := e.Profiles.Get(context.Background(), profileAssociate(1))
	must(t, err)
	if n := len(got.Qualifications()); n != profile.MaxQualifications {
		t.Fatalf("%d qualifications came back", n)
	}
	if diff := profileDiff(got, p); diff != "" {
		t.Fatalf("the full profile differs: %s", diff)
	}
}

// Associate ids are compared exactly: the other case, a prefix and a padded id are other profiles.
func profileIdsCompareExactly(t *testing.T, e Env) {
	ctx := context.Background()
	saveProfile(t, e, newProfile(t, "Ana-01", "WH1", ""))
	saveProfile(t, e, newProfile(t, "ana-01", "WH2", ""))
	for _, id := range []shared.AssociateId{"Ana-01", "ana-01"} {
		got, err := e.Profiles.Get(ctx, id)
		must(t, err)
		if got.AssociateId() != id {
			t.Fatalf("Get(%q) = %q", id, got.AssociateId())
		}
	}
	for _, miss := range []shared.AssociateId{"ANA-01", "Ana-0", "Ana-01 ", "", shared.AssociateId(strings.Repeat("x", 64))} {
		if _, err := e.Profiles.Get(ctx, miss); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get(%q) = %v, want not found", miss, err)
		}
	}
}

// A unit of work that fails after a save leaves no profile behind, and one that commits keeps it.
func profileRollback(t *testing.T, e Env) {
	ctx := context.Background()
	boom := errors.New("boom")
	err := e.UoW.Do(ctx, func(ctx context.Context) error {
		must(t, e.Profiles.Save(ctx, newProfile(t, profileAssociate(1), "WH1", ""), 0))
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	if _, err := e.Profiles.Get(ctx, profileAssociate(1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("the rolled-back profile is stored: %v", err)
	}
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		return e.Profiles.Save(ctx, newProfile(t, profileAssociate(1), "WH1", ""), 0)
	}))
	if _, err := e.Profiles.Get(ctx, profileAssociate(1)); err != nil {
		t.Fatalf("the committed profile is missing: %v", err)
	}
	// A later unit that updates it and fails leaves it as the earlier unit committed it.
	err = e.UoW.Do(ctx, func(ctx context.Context) error {
		p, err := e.Profiles.GetForUpdate(ctx, profileAssociate(1))
		must(t, err)
		loaded := int64(p.Version())
		grantQualification(t, p, "Forklift", "2026-12-01", "")
		must(t, e.Profiles.Save(ctx, p, loaded))
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	kept, err := e.Profiles.Get(ctx, profileAssociate(1))
	must(t, err)
	if kept.Version() != 1 || len(kept.Qualifications()) != 0 {
		t.Fatalf("the rolled-back update is stored: %+v", kept.Snapshot())
	}
}

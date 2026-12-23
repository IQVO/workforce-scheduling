package repocontract

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// A listing row carries the whole profile: every qualification it holds, not only the one the
// filter matched, so a query that joins the qualification rows and keeps the matching ones fails.
func profileListCarriesEveryQualification(t *testing.T, e Env) {
	seedProfiles(t, e)
	ctx := context.Background()
	stored, err := e.Profiles.Get(ctx, "A1")
	must(t, err)
	if len(stored.Qualifications()) != 2 {
		t.Fatalf("the fixture changed: A1 holds %d qualifications", len(stored.Qualifications()))
	}
	for _, name := range []shared.QualificationName{"Forklift", "Reach"} {
		got, err := e.Profiles.List(ctx, repository.ProfileFilter{QualifiedFor: name, On: localDate(t, "2026-12-15"), Limit: 50})
		must(t, err)
		var found *profile.WorkProfile
		for _, p := range got {
			if p.AssociateId() == "A1" {
				found = p
			}
		}
		if found == nil {
			t.Fatalf("A1 is not listed for %s", name)
		}
		if diff := profileDiff(found, stored); diff != "" {
			t.Fatalf("the listed A1 (filter %s) is not the stored one: %s", name, diff)
		}
	}
}

// keyBoundaries are ids and names at the limit of the rule, in bytewise order: 64 ASCII bytes, a
// short one, and 32 two-byte runes (64 bytes) that sort after every ASCII byte.
var keyBoundaries = []string{strings.Repeat("a", 64), "b", strings.Repeat("\u00e9", 32)}

// An associate id and a qualification name of 64 bytes, ASCII or 32 two-byte runes, are saved, read,
// listed, paged over and found by the qualified-for filter.
func profileKeysAtTheLimit(t *testing.T, e Env) {
	ctx := context.Background()
	for _, key := range keyBoundaries {
		p := newProfile(t, shared.AssociateId(key), "WH1", "")
		saveProfile(t, e, p)
		grantAndSave(t, e, p, "short", "2026-12-01", "")
		grantAndSave(t, e, p, key, "2026-12-01", "")
		got, err := e.Profiles.Get(ctx, shared.AssociateId(key))
		must(t, err)
		if diff := profileDiff(got, p); diff != "" || !got.Holds(shared.QualificationName(key), localDate(t, "2026-12-15")) {
			t.Fatalf("the profile of %d bytes did not come back whole: %s", len(key), diff)
		}
	}
	for _, limit := range []int{1, 2, 3} {
		if got := pageAllProfiles(t, e, repository.ProfileFilter{Limit: limit}); !reflect.DeepEqual(got, keyBoundaries) {
			t.Fatalf("limit %d paged %v", limit, got)
		}
	}
	for _, key := range keyBoundaries {
		got := listProfiles(t, e, repository.ProfileFilter{QualifiedFor: shared.QualificationName(key), On: localDate(t, "2026-12-15"), Limit: 10})
		if !reflect.DeepEqual(got, []string{key}) {
			t.Fatalf("qualified for %q (%d bytes) = %v", key, len(key), got)
		}
	}
}

// Instants keep their microseconds, in any zone: a column that rounds to the millisecond or the
// second fails. The aggregate keeps what the clock gives; a store keeps at least microseconds.
func profileInstantsKeepMicroseconds(t *testing.T, e Env) {
	ctx := context.Background()
	registered := created.Add(123456 * time.Microsecond).In(time.FixedZone("", -3*3600))
	p, err := profile.Register(registered, "A1", profile.Contract{HomeSite: "WH1", Employment: profile.Employee})
	must(t, err)
	saveProfile(t, e, p)
	later := registered.Add(24*time.Hour + 654321*time.Microsecond).UTC()
	loaded, err := e.Profiles.GetForUpdate(ctx, "A1")
	must(t, err)
	must(t, loaded.ChangeContract(later, profile.Contract{HomeSite: "WH2", Employment: profile.Employee}))
	must(t, e.Profiles.Save(ctx, loaded, 1))
	for _, read := range []func() (*profile.WorkProfile, error){
		func() (*profile.WorkProfile, error) { return e.Profiles.Get(ctx, "A1") },
		func() (*profile.WorkProfile, error) {
			l, err := e.Profiles.List(ctx, repository.ProfileFilter{Limit: 5})
			if err != nil || len(l) != 1 {
				t.Fatalf("List = %v, %v", l, err)
			}
			return l[0], nil
		},
	} {
		got, err := read()
		must(t, err)
		if !got.RegisteredAt().Equal(registered) || !got.UpdatedAt().Equal(later) {
			t.Fatalf("instants %s and %s, want %s and %s", got.RegisteredAt().Format(time.RFC3339Nano), got.UpdatedAt().Format(time.RFC3339Nano),
				registered.Format(time.RFC3339Nano), later.Format(time.RFC3339Nano))
		}
	}
}

// Two spellings of one letter are two identities: the precomposed and the decomposed associate id
// are two profiles, and the two names of a qualification are two qualifications. Nothing folds.
func profileUnicodeSpellingsAreDistinct(t *testing.T, e Env) {
	ctx := context.Background()
	const nfc, nfd = "caf\u00e9-1", "cafe\u0301-1"
	for i, id := range []string{nfc, nfd} {
		p := newProfile(t, shared.AssociateId(id), "WH1", "")
		saveProfile(t, e, p)
		grantAndSave(t, e, p, []string{nfc, nfd}[i], "2026-12-01", "")
	}
	for i, id := range []string{nfc, nfd} {
		got, err := e.Profiles.Get(ctx, shared.AssociateId(id))
		must(t, err)
		if got.AssociateId().String() != id || len(got.Qualifications()) != 1 || got.Qualifications()[0].Name.String() != []string{nfc, nfd}[i] {
			t.Fatalf("%q came back as %+v", id, got.Snapshot())
		}
	}
	if got := pageAllProfiles(t, e, repository.ProfileFilter{Limit: 1}); !reflect.DeepEqual(got, []string{nfd, nfc}) {
		t.Fatalf("paged %q, want the decomposed id first (byte order)", got)
	}
	on := localDate(t, "2026-12-15")
	if got := listProfiles(t, e, repository.ProfileFilter{QualifiedFor: nfc, On: on, Limit: 10}); !reflect.DeepEqual(got, []string{nfc}) {
		t.Fatalf("qualified for the precomposed name = %q", got)
	}
	if got := listProfiles(t, e, repository.ProfileFilter{QualifiedFor: nfd, On: on, Limit: 10}); !reflect.DeepEqual(got, []string{nfd}) {
		t.Fatalf("qualified for the decomposed name = %q", got)
	}
}

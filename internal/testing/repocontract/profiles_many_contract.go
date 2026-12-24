package repocontract

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// GetMany returns the stored profiles among the ids, whole (with every qualification), in one read: an id with no
// profile, a repeated id and an id no row can hold (a NUL byte, invalid UTF-8) are not errors, and an empty list is an
// empty answer.
func profileGetMany(t *testing.T, e Env) {
	ctx := context.Background()
	for n := 1; n <= 3; n++ {
		p := newProfile(t, profileAssociate(n), "WH1", "")
		grantQualification(t, p, "PICK", "2026-12-01", "")
		if n == 2 {
			grantQualification(t, p, "FORKLIFT", "2026-12-05", "2027-01-31")
		}
		saveProfile(t, e, p)
	}
	ids := []shared.AssociateId{profileAssociate(3), profileAssociate(1), profileAssociate(99), profileAssociate(1), "bad\x00id", "bad\xffid", profileAssociate(2)}
	got, err := e.Profiles.GetMany(ctx, ids)
	if err != nil {
		t.Fatalf("GetMany: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("GetMany returned %d profiles, want 3 (the missing, repeated and invalid ids add none)", len(got))
	}
	for n := 1; n <= 3; n++ {
		want, err := e.Profiles.Get(ctx, profileAssociate(n))
		if err != nil {
			t.Fatal(err)
		}
		p, ok := got[profileAssociate(n)]
		if !ok {
			t.Fatalf("GetMany lost %s", profileAssociate(n))
		}
		if d := profileDiff(p, want); d != "" {
			t.Fatalf("GetMany of %s differs from Get: %s", profileAssociate(n), d)
		}
	}
	if len(got[profileAssociate(2)].Qualifications()) != 2 {
		t.Fatalf("GetMany dropped a qualification of %s", profileAssociate(2))
	}
	for _, none := range [][]shared.AssociateId{nil, {}, {profileAssociate(99)}} {
		if got, err := e.Profiles.GetMany(ctx, none); err != nil || len(got) != 0 {
			t.Fatalf("GetMany(%v) = %d profiles, %v; want none", none, len(got), err)
		}
	}
}

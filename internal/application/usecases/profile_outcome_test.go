package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
)

func grantCmd(id, name, from, until string) usecases.GrantQualificationCmd {
	return usecases.GrantQualificationCmd{AssociateId: id, Qualification: name, ValidFrom: from, ValidUntil: until}
}

// GrantOrRenewQualification says whether the name was held: a new name is not a renewal, a held one is, and so
// is an expired one; a refused grant says nothing.
func TestGrantOrRenewQualificationSaysWhetherTheNameWasHeld(t *testing.T) {
	e := newProfileEnv(t)
	e.register(employeeCmd("A100"))
	ctx := context.Background()
	v, renewed, err := e.svc.GrantOrRenewQualification(ctx, grantCmd("A100", "Forklift", "2026-12-01", "2026-12-21"))
	if err != nil || renewed || v.Version != 2 {
		t.Fatalf("a new name: renewed %v, %v, version %d", renewed, err, v.Version)
	}
	v, renewed, err = e.svc.GrantOrRenewQualification(ctx, grantCmd("A100", "Forklift", "2026-12-01", "2027-06-30"))
	if err != nil || !renewed || v.Version != 3 {
		t.Fatalf("a held name: renewed %v, %v, version %d", renewed, err, v.Version)
	}
	e.clock.Set(t0.AddDate(1, 0, 0)) // the window ended long ago, and the name is still held
	v, renewed, err = e.svc.GrantOrRenewQualification(ctx, grantCmd("A100", "Forklift", "2026-12-01", "2028-06-30"))
	if err != nil || !renewed || v.Version != 4 {
		t.Fatalf("an expired name: renewed %v, %v, version %d", renewed, err, v.Version)
	}
	if _, renewed, err = e.svc.GrantOrRenewQualification(ctx, grantCmd("A100", "Forklift", "2026-12-01", "2028-06-30")); !errors.Is(err, profile.ErrNoChange) || renewed {
		t.Fatalf("the same window: renewed %v, %v", renewed, err)
	}
}

// A name of another case is another name, so it is new and not a renewal; GrantQualification is the same
// command without the flag.
func TestAnotherCaseIsANewQualification(t *testing.T) {
	e := newProfileEnv(t)
	e.register(employeeCmd("A100"))
	ctx := context.Background()
	e.grant("A100", "Forklift", "2026-12-01", "")
	if _, renewed, err := e.svc.GrantOrRenewQualification(ctx, grantCmd("A100", "forklift", "2026-12-01", "")); err != nil || renewed {
		t.Fatalf("another case: renewed %v, %v", renewed, err)
	}
	if got, err := e.svc.GrantQualification(ctx, grantCmd("A100", "pick", "2026-12-01", "")); err != nil || len(got.Qualifications) != 3 {
		t.Fatalf("GrantQualification = %+v, %v", got, err)
	}
}

// The refusal of the 65th name counts the expired qualifications as of the day of the command (UTC), the
// ones that end on that day are not expired, the ones without an end never are.
func TestTheSixtyFifthQualificationSaysHowManyHaveExpired(t *testing.T) {
	e := newProfileEnv(t)
	e.register(employeeCmd("A100"))
	for i := range 64 {
		until := ""
		switch {
		case i < 5:
			until = "2026-12-21" // expired from the 22nd
		case i < 7:
			until = "2026-12-22" // ends on the day of the refusal: not expired
		}
		e.grant("A100", fmt.Sprintf("q%02d", i), "2026-12-01", until)
	}
	e.clock.Set(time.Date(2026, 12, 22, 23, 59, 0, 0, time.UTC))
	_, _, err := e.svc.GrantOrRenewQualification(context.Background(), grantCmd("A100", "extra", "2026-12-01", ""))
	if !errors.Is(err, profile.ErrTooManyQualifications) || !strings.Contains(err.Error(), "5 of the 64 held have expired by 2026-12-22") {
		t.Fatalf("error = %v, want the count of the 5 expired", err)
	}
	if got := len(e.store.Appended()); got != 64 {
		t.Fatalf("%d events, want the 64 grants only: a refusal appends nothing", got)
	}
}

// A miss of a profile is both ErrProfileNotFound and ports.ErrNotFound, on every path that loads one.
func TestAMissingProfileIsBothSentinels(t *testing.T) {
	e := newProfileEnv(t)
	ctx := context.Background()
	for name, err := range map[string]error{
		"get":    func() error { _, err := e.svc.GetProfile(ctx, "ZZ"); return err }(),
		"revoke": func() error { _, err := e.svc.RevokeQualification(ctx, "ZZ", "x"); return err }(),
		"grant": func() error {
			_, _, err := e.svc.GrantOrRenewQualification(ctx, grantCmd("ZZ", "x", "2026-12-01", ""))
			return err
		}(),
		"change": func() error {
			_, err := e.svc.ChangeProfileContract(ctx, usecases.ChangeProfileContractCmd{AssociateId: "ZZ", ProfileContractSpec: employeeCmd("x").ProfileContractSpec})
			return err
		}(),
	} {
		if !errors.Is(err, usecases.ErrProfileNotFound) || !errors.Is(err, ports.ErrNotFound) {
			t.Errorf("%s: %v is not both sentinels", name, err)
		}
	}
	e.register(employeeCmd("A100"))
	if _, err := e.svc.GetProfile(ctx, "A100"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.GetProfile(ctx, " "); errors.Is(err, usecases.ErrProfileNotFound) {
		t.Fatalf("an invalid id is not a miss: %v", err)
	}
}

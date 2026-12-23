package usecases_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// A clock that answers in a non-UTC zone must still produce view instants in UTC (RFC 3339 with Z).
// Kills the mutants that format RegisteredAt or UpdatedAt without .UTC() in toProfileView.
func TestProfileViewInstantsAreUTCWhateverTheClockZone(t *testing.T) {
	zone := time.FixedZone("", 5*3600+1800)
	local := time.Date(2026, 12, 1, 9, 30, 0, 0, zone) // 04:00:00Z
	e := newProfileEnv(t)
	e.clock.Set(local)
	v := e.register(employeeCmd("A1"))
	if v.RegisteredAt != "2026-12-01T04:00:00Z" || v.UpdatedAt != "2026-12-01T04:00:00Z" {
		t.Fatalf("register view instants = %s %s", v.RegisteredAt, v.UpdatedAt)
	}
	e.clock.Set(local.Add(2 * time.Hour)) // 06:00:00Z
	v, err := e.svc.ChangeProfileContract(context.Background(), usecases.ChangeProfileContractCmd{
		AssociateId: "A1", ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: "WH1", Employment: "EMPLOYEE", ContractedWeeklyMinutes: 60},
	})
	if err != nil {
		t.Fatal(err)
	}
	if v.RegisteredAt != "2026-12-01T04:00:00Z" || v.UpdatedAt != "2026-12-01T06:00:00Z" {
		t.Fatalf("change view instants = %s %s", v.RegisteredAt, v.UpdatedAt)
	}
	got, err := e.svc.GetProfile(context.Background(), "A1")
	if err != nil || got.UpdatedAt != "2026-12-01T06:00:00Z" {
		t.Fatalf("get view = %+v, %v", got, err)
	}
}

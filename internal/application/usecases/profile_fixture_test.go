package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// penv is a ProfileService over the twin, with the clock counted.
type penv struct {
	t     *testing.T
	store *memory.Store
	clock *countingClock
	svc   *usecases.ProfileService
}

func newProfileEnv(t *testing.T) *penv { return newProfileEnvWith(t, func(*usecases.ProfileDeps) {}) }

// newProfileEnvWith is newProfileEnv with the ports adjusted: a failing double around the twin.
func newProfileEnvWith(t *testing.T, adjust func(*usecases.ProfileDeps)) *penv {
	t.Helper()
	s := memory.NewStore()
	e := &penv{t: t, store: s, clock: &countingClock{FixedClock: memory.NewFixedClock(t0)}}
	deps := usecases.ProfileDeps{Profiles: s.Profiles(), UoW: s, Clock: e.clock, Events: s}
	adjust(&deps)
	e.svc = usecases.NewProfileService(deps)
	return e
}

// employeeCmd registers an employee of WH1 with 2400 weekly minutes.
func employeeCmd(id string) usecases.RegisterProfileCmd {
	return usecases.RegisterProfileCmd{AssociateId: id, ProfileContractSpec: usecases.ProfileContractSpec{
		HomeSite: "WH1", Employment: "EMPLOYEE", ContractedWeeklyMinutes: 2400,
	}}
}

// agencyCmd registers an agency worker of WH2 engaged until 2027-03-31.
func agencyCmd(id string) usecases.RegisterProfileCmd {
	return usecases.RegisterProfileCmd{AssociateId: id, ProfileContractSpec: usecases.ProfileContractSpec{
		HomeSite: "WH2", Employment: "AGENCY", EngagementEndsOn: "2027-03-31",
	}}
}

func (e *penv) register(cmd usecases.RegisterProfileCmd) views.WorkProfileView {
	e.t.Helper()
	v, err := e.svc.RegisterProfile(context.Background(), cmd)
	must(e.t, err)
	return v
}

func (e *penv) grant(id, name, from, until string) views.WorkProfileView {
	e.t.Helper()
	v, err := e.svc.GrantQualification(context.Background(), usecases.GrantQualificationCmd{AssociateId: id, Qualification: name, ValidFrom: from, ValidUntil: until})
	must(e.t, err)
	return v
}

// fingerprint is everything stored and appended: a refused command must leave it as it was.
func (e *penv) fingerprint() string {
	e.t.Helper()
	rows, err := e.store.Profiles().List(context.Background(), repository.ProfileFilter{Limit: 10000})
	must(e.t, err)
	out := ""
	for _, p := range rows {
		out += fmt.Sprintf("%+v\n", p.Snapshot())
	}
	return out + fmt.Sprint(e.store.EventNames())
}

// grantedEvent returns the n-th appended event as a QualificationGranted.
func (e *penv) grantedEvent(n int) profile.QualificationGranted {
	e.t.Helper()
	events := e.store.Appended()
	if n >= len(events) {
		e.t.Fatalf("event %d does not exist, %d appended", n, len(events))
	}
	ev, ok := events[n].(profile.QualificationGranted)
	if !ok {
		e.t.Fatalf("event %d is %T, want QualificationGranted", n, events[n])
	}
	return ev
}

// brokenProfiles fails the operations named in fail with errBoom and forwards the others.
type brokenProfiles struct {
	ports.ProfileRepo
	fail map[string]bool
}

func (b brokenProfiles) Save(ctx context.Context, p *profile.WorkProfile, expected int64) error {
	if b.fail["save"] {
		return errBoom
	}
	return b.ProfileRepo.Save(ctx, p, expected)
}

func (b brokenProfiles) Get(ctx context.Context, id shared.AssociateId) (*profile.WorkProfile, error) {
	if b.fail["get"] {
		return nil, errBoom
	}
	return b.ProfileRepo.Get(ctx, id)
}

func (b brokenProfiles) GetForUpdate(ctx context.Context, id shared.AssociateId) (*profile.WorkProfile, error) {
	if b.fail["lock"] {
		return nil, errBoom
	}
	return b.ProfileRepo.GetForUpdate(ctx, id)
}

func (b brokenProfiles) List(ctx context.Context, f repository.ProfileFilter) ([]*profile.WorkProfile, error) {
	if b.fail["list"] {
		return nil, errBoom
	}
	return b.ProfileRepo.List(ctx, f)
}

// profileRefusal is one command that must be refused with a sentinel and change nothing.
type profileRefusal struct {
	name string
	run  func(e *penv) error
	want error
}

func runProfileRefusals(t *testing.T, rows []profileRefusal) {
	t.Helper()
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			e := newProfileEnv(t)
			e.register(employeeCmd("A100"))
			e.grant("A100", "Forklift", "2026-12-01", "")
			before := e.fingerprint()
			if err := r.run(e); !errors.Is(err, r.want) {
				t.Fatalf("error = %v, want %v", err, r.want)
			}
			if after := e.fingerprint(); after != before {
				t.Fatalf("a refused command changed the store or the events:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}

// hidingProfiles reads as if nothing were stored, so a registration reaches Save and meets the
// stored profile there, the way a writer that lost a race does.
type hidingProfiles struct{ ports.ProfileRepo }

func (h hidingProfiles) GetForUpdate(_ context.Context, id shared.AssociateId) (*profile.WorkProfile, error) {
	return nil, ports.ErrNotFound
}

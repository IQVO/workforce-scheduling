package usecases_test

import (
	"context"
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
)

func brokenProfileEnv(t *testing.T) (*penv, map[string]bool, *failingSink) {
	t.Helper()
	fail := map[string]bool{}
	sink := &failingSink{}
	e := newProfileEnvWith(t, func(d *usecases.ProfileDeps) {
		d.Profiles = brokenProfiles{ProfileRepo: d.Profiles, fail: fail}
		sink.EventSink = d.Events
		d.Events = sink
	})
	return e, fail, sink
}

// A repository that fails is an error the command returns as it is, with nothing changed.
func TestProfileRepositoryFailuresAreReturnedAndChangeNothing(t *testing.T) {
	ctx := context.Background()
	spec := agencyCmd("x").ProfileContractSpec
	rows := []struct {
		name string
		fail string
		run  func(e *penv) error
	}{
		{"register: lock", "lock", func(e *penv) error { _, err := e.svc.RegisterProfile(ctx, employeeCmd("A200")); return err }},
		{"register: save", "save", func(e *penv) error { _, err := e.svc.RegisterProfile(ctx, employeeCmd("A200")); return err }},
		{"change contract: lock", "lock", func(e *penv) error {
			_, err := e.svc.ChangeProfileContract(ctx, usecases.ChangeProfileContractCmd{AssociateId: "A100", ProfileContractSpec: spec})
			return err
		}},
		{"change contract: save", "save", func(e *penv) error {
			_, err := e.svc.ChangeProfileContract(ctx, usecases.ChangeProfileContractCmd{AssociateId: "A100", ProfileContractSpec: spec})
			return err
		}},
		{"grant: lock", "lock", func(e *penv) error {
			_, err := e.svc.GrantQualification(ctx, usecases.GrantQualificationCmd{AssociateId: "A100", Qualification: "Reach", ValidFrom: "2026-12-01"})
			return err
		}},
		{"grant: save", "save", func(e *penv) error {
			_, err := e.svc.GrantQualification(ctx, usecases.GrantQualificationCmd{AssociateId: "A100", Qualification: "Reach", ValidFrom: "2026-12-01"})
			return err
		}},
		{"revoke: lock", "lock", func(e *penv) error { _, err := e.svc.RevokeQualification(ctx, "A100", "Forklift"); return err }},
		{"revoke: save", "save", func(e *penv) error { _, err := e.svc.RevokeQualification(ctx, "A100", "Forklift"); return err }},
		{"get", "get", func(e *penv) error { _, err := e.svc.GetProfile(ctx, "A100"); return err }},
		{"list", "list", func(e *penv) error { _, err := e.svc.ListProfiles(ctx, usecases.ProfileQuery{}); return err }},
		{"list qualified", "list", func(e *penv) error {
			_, err := e.svc.ListQualified(ctx, usecases.QualifiedQuery{Qualification: "Forklift", On: "2026-12-21"})
			return err
		}},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			e, fail, _ := brokenProfileEnv(t)
			e.register(employeeCmd("A100"))
			e.grant("A100", "Forklift", "2026-12-01", "")
			before := e.fingerprint()
			fail[r.fail] = true
			if err := r.run(e); !errors.Is(err, errBoom) {
				t.Fatalf("error = %v, want the repository's error", err)
			}
			delete(fail, r.fail)
			if after := e.fingerprint(); after != before {
				t.Fatalf("a failed command changed the store:\n%s", after)
			}
		})
	}
}

// A sink that fails after a successful save takes the save back with it: the unit of work rolls the
// profile and the events back together, and the failed Append is the only one attempted.
func TestAFailingSinkRollsTheProfileBack(t *testing.T) {
	ctx := context.Background()
	for _, run := range []struct {
		name string
		run  func(e *penv) error
	}{
		{"grant", func(e *penv) error {
			_, err := e.svc.GrantQualification(ctx, usecases.GrantQualificationCmd{AssociateId: "A100", Qualification: "Reach", ValidFrom: "2026-12-01"})
			return err
		}},
		{"revoke", func(e *penv) error { _, err := e.svc.RevokeQualification(ctx, "A100", "Forklift"); return err }},
	} {
		t.Run(run.name, func(t *testing.T) {
			e, _, sink := brokenProfileEnv(t)
			e.register(employeeCmd("A100"))
			e.grant("A100", "Forklift", "2026-12-01", "")
			before := e.fingerprint()
			calls := sink.calls
			sink.failAt = calls + 1
			if err := run.run(e); !errors.Is(err, errBoom) {
				t.Fatalf("error = %v", err)
			}
			if after := e.fingerprint(); after != before || sink.calls != calls+1 {
				t.Fatalf("a failed Append left a trace (calls %d):\n%s", sink.calls-calls, after)
			}
		})
	}
}

// A command that raises no event never calls the sink; one that raises events calls it once.
func TestTheSinkIsCalledOnlyWhenThereAreEvents(t *testing.T) {
	e, _, sink := brokenProfileEnv(t)
	e.register(employeeCmd("A100"))
	_, err := e.svc.ChangeProfileContract(context.Background(), usecases.ChangeProfileContractCmd{AssociateId: "A100", ProfileContractSpec: agencyCmd("x").ProfileContractSpec})
	must(t, err)
	if sink.calls != 0 {
		t.Fatalf("the sink was called %d times for commands without events", sink.calls)
	}
	e.grant("A100", "Forklift", "2026-12-01", "")
	if sink.calls != 1 {
		t.Fatalf("the sink was called %d times, want 1", sink.calls)
	}
}

// A store that finds the profile there already after the check is the same refusal.
func TestARegistrationLosingTheRaceIsProfileExists(t *testing.T) {
	e, _, _ := brokenProfileEnv(t)
	e.register(employeeCmd("A100"))
	racy := newProfileEnvWith(t, func(d *usecases.ProfileDeps) {
		d.Profiles = hidingProfiles{ProfileRepo: e.store.Profiles()}
		d.UoW, d.Events = e.store, e.store
	})
	if _, err := racy.svc.RegisterProfile(context.Background(), employeeCmd("A100")); !errors.Is(err, profile.ErrProfileExists) {
		t.Fatalf("error = %v, want ErrProfileExists", err)
	}
}

package usecases_test

import (
	"context"
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

type downRoster struct {
	ports.RosterFacts
	shifts, bookings, cancelled bool
}

func (r downRoster) Shifts(ctx context.Context, ids []shared.ScheduledShiftId) (map[shared.ScheduledShiftId]schedule.ShiftFact, error) {
	if r.shifts {
		return nil, errBoom
	}
	return r.RosterFacts.Shifts(ctx, ids)
}

func (r downRoster) Bookings(ctx context.Context, a []shared.AssociateId, from, to shared.LocalDate, except schedule.ScheduleKey) (map[shared.AssociateId][]schedule.Booking, error) {
	if r.bookings {
		return nil, errBoom
	}
	return r.RosterFacts.Bookings(ctx, a, from, to, except)
}

func (r downRoster) CancelledAssignments(ctx context.Context, k []schedule.ScheduleKey) (map[schedule.ScheduleKey]int, error) {
	if r.cancelled {
		return nil, errBoom
	}
	return r.RosterFacts.CancelledAssignments(ctx, k)
}

type downProfiles struct{ ports.ProfileRepo }

func (downProfiles) GetMany(context.Context, []shared.AssociateId) (map[shared.AssociateId]*profile.WorkProfile, error) {
	return nil, errBoom
}

type downRules struct{ ports.RulePolicyRepo }

func (downRules) Get(context.Context, shared.SiteCode) (*rules.WorkRulePolicy, error) {
	return nil, errBoom
}

type downSchedules struct{ ports.ScheduleRepo }

func (downSchedules) Get(context.Context, schedule.ScheduleKey) (*schedule.WorkSchedule, error) {
	return nil, errBoom
}

func (downSchedules) GetForUpdate(context.Context, schedule.ScheduleKey) (*schedule.WorkSchedule, error) {
	return nil, errBoom
}

func (downSchedules) List(context.Context, repository.ScheduleFilter) ([]repository.ScheduleSummary, error) {
	return nil, errBoom
}

// A port that fails fails the command with its own error, whichever port and whichever command, and changes nothing.
func TestAFailingPortFailsTheCommandWithItsOwnError(t *testing.T) {
	type cmd func(e *senv, mon string) error
	assign := func(e *senv, mon string) error { _, err := e.assign(ref, "A1", mon, ""); return err }
	publish := func(e *senv, mon string) error { _, err := e.publish(ref); return err }
	get := func(e *senv, mon string) error { _, err := e.svc.GetSchedule(context.Background(), ref); return err }
	list := func(e *senv, mon string) error {
		_, err := e.svc.ListSchedules(context.Background(), usecases.ScheduleQuery{})
		return err
	}
	unassign := func(e *senv, mon string) error {
		_, err := e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A1", ScheduledShiftId: mon})
		return err
	}
	for name, tc := range map[string]struct {
		adjust func(*usecases.ScheduleDeps)
		run    cmd
	}{
		"shifts on assign":     {func(d *usecases.ScheduleDeps) { d.Roster = downRoster{d.Roster, true, false, false} }, assign},
		"bookings on assign":   {func(d *usecases.ScheduleDeps) { d.Roster = downRoster{d.Roster, false, true, false} }, assign},
		"profiles on assign":   {func(d *usecases.ScheduleDeps) { d.Profiles = downProfiles{d.Profiles} }, assign},
		"rules on assign":      {func(d *usecases.ScheduleDeps) { d.Rules = downRules{d.Rules} }, assign},
		"rules on unassign":    {func(d *usecases.ScheduleDeps) { d.Rules = downRules{d.Rules} }, unassign},
		"shifts on publish":    {func(d *usecases.ScheduleDeps) { d.Roster = downRoster{d.Roster, true, false, false} }, publish},
		"bookings on publish":  {func(d *usecases.ScheduleDeps) { d.Roster = downRoster{d.Roster, false, true, false} }, publish},
		"profiles on publish":  {func(d *usecases.ScheduleDeps) { d.Profiles = downProfiles{d.Profiles} }, publish},
		"rules on publish":     {func(d *usecases.ScheduleDeps) { d.Rules = downRules{d.Rules} }, publish},
		"cancelled on get":     {func(d *usecases.ScheduleDeps) { d.Roster = downRoster{d.Roster, false, false, true} }, get},
		"cancelled on list":    {func(d *usecases.ScheduleDeps) { d.Roster = downRoster{d.Roster, false, false, true} }, list},
		"cancelled on publish": {func(d *usecases.ScheduleDeps) { d.Roster = downRoster{d.Roster, false, false, true} }, publish},
		"schedules on get":     {func(d *usecases.ScheduleDeps) { d.Schedules = downSchedules{d.Schedules} }, get},
		"schedules on assign":  {func(d *usecases.ScheduleDeps) { d.Schedules = downSchedules{d.Schedules} }, assign},
		"schedules on publish": {func(d *usecases.ScheduleDeps) { d.Schedules = downSchedules{d.Schedules} }, publish},
		"schedules on list":    {func(d *usecases.ScheduleDeps) { d.Schedules = downSchedules{d.Schedules} }, list},
	} {
		t.Run(name, func(t *testing.T) {
			var down bool
			e := newSchedEnvWith(t, func(d *usecases.ScheduleDeps) {
				if down {
					tc.adjust(d)
				}
			})
			e.person("A1", "WH1")
			e.policy(func(*usecases.SetWorkRulesCmd) {})
			e.open(ref)
			mon := e.shift("WH1", "MON", "2026-12-28", "08:00", "16:00")
			e.mustAssign(ref, "A1", mon)
			// Rebuild the service with the failing port over the same store.
			down = true
			broken := newSchedEnvWith(t, func(d *usecases.ScheduleDeps) {
				s := e.store
				*d = usecases.ScheduleDeps{Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(), Availability: e.avail, UoW: s, Clock: e.clock, Events: s, Coverage: s.Coverage(),
					Adherence: usecases.NewAdherenceProjector(s.Adherence(), s, adherence.DefaultConfig())}
				tc.adjust(d)
			})
			before := e.fingerprint()
			if err := tc.run(broken, mon); !errors.Is(err, errBoom) {
				t.Fatalf("err = %v, want the port's error", err)
			}
			if e.fingerprint() != before {
				t.Fatal("a failed command changed the store")
			}
		})
	}
}

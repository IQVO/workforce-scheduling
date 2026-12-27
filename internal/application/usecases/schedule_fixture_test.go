package usecases_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// scriptedAvailability is the availability port a test controls: the windows it blocks per associate and the
// calls it saw.
type scriptedAvailability struct {
	blocked map[string][]schedule.Window
	calls   []string
	err     error
}

func (a *scriptedAvailability) Blocked(_ context.Context, who shared.AssociateId, from, to time.Time) ([]schedule.Window, error) {
	a.calls = append(a.calls, fmt.Sprintf("%s %s %s", who, from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339)))
	return a.blocked[who.String()], a.err
}

// senv is a ScheduleService over the twin, with the calendar, profile and rule services that fill the facts, the clock
// counted and the availability scripted.
type senv struct {
	t        *testing.T
	store    *memory.Store
	clock    *countingClock
	avail    *scriptedAvailability
	cal      *usecases.Service
	profiles *usecases.ProfileService
	rules    *usecases.RulesService
	svc      *usecases.ScheduleService
	// cfg is the configuration of the adherence the service and the helpers were built with.
	cfg adherence.Config
	// planVersion numbers the labour plans a test records.
	planVersion int
}

func newSchedEnv(t *testing.T) *senv { return newSchedEnvWith(t, func(*usecases.ScheduleDeps) {}) }

// newSchedEnvWith is newSchedEnv with the ports adjusted: a failing or scripted double around the twin.
// floorConfig is the configuration of a deployment that collects the facts of the floor: the default one with the flag on.
func floorConfig() adherence.Config {
	c := adherence.DefaultConfig()
	c.FactsCollected = true
	return c
}

func newSchedEnvWith(t *testing.T, adjust func(*usecases.ScheduleDeps)) *senv {
	t.Helper()
	return newSchedEnvCfg(t, floorConfig(), adjust)
}

// newSchedEnvCfg is newSchedEnvWith with the configuration of the adherence chosen.
func newSchedEnvCfg(t *testing.T, cfg adherence.Config, adjust func(*usecases.ScheduleDeps)) *senv {
	t.Helper()
	s := memory.NewStore()
	e := &senv{t: t, store: s, clock: &countingClock{FixedClock: memory.NewFixedClock(t0)}, avail: &scriptedAvailability{blocked: map[string][]schedule.Window{}}, cfg: cfg}
	e.cal = usecases.NewService(usecases.Deps{Patterns: s.Patterns(), Shifts: s.Shifts(), Rules: s.RulePolicies(), UoW: s, Clock: e.clock, Ids: memory.NewSeqIds(), Events: s})
	e.profiles = usecases.NewProfileService(usecases.ProfileDeps{Profiles: s.Profiles(), UoW: s, Clock: e.clock, Events: s})
	e.rules = usecases.NewRulesService(usecases.RulesDeps{Rules: s.RulePolicies(), UoW: s, Clock: e.clock, Events: s})
	deps := usecases.ScheduleDeps{
		Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(), Availability: e.avail,
		UoW: s, Clock: e.clock, Events: s, Coverage: s.Coverage(),
		Adherence: usecases.NewAdherenceProjector(s.Adherence(), s, cfg),
	}
	adjust(&deps)
	e.svc = usecases.NewScheduleService(deps)
	return e
}

// ref is the four-week schedule of WH1 from Monday 2026-12-21 to Sunday 2027-01-17.
var ref = usecases.ScheduleRef{Site: "WH1", From: "2026-12-21", To: "2027-01-17"}

func (e *senv) open(r usecases.ScheduleRef) views.ScheduleView {
	e.t.Helper()
	v, err := e.svc.OpenSchedule(context.Background(), r)
	must(e.t, err)
	return v
}

// shift declares a one-off shift of the site on the date between the two clock times (UTC, HH:MM; the end is the next
// day when it is not after the start) and returns its id.
func (e *senv) shift(site, code, date, start, end string) string {
	e.t.Helper()
	d, err := shared.ParseLocalDate(date)
	must(e.t, err)
	endDay := d
	if end <= start {
		endDay = d.AddDays(1)
	}
	v, err := e.cal.DeclareShift(context.Background(), usecases.DeclareShiftCmd{
		Site: site, Code: code, Date: date, Window: usecases.WindowInput{Start: date + "T" + start + ":00Z", End: endDay.String() + "T" + end + ":00Z"},
	})
	must(e.t, err)
	return v.Id
}

// person registers an employee based at the site.
func (e *senv) person(id, home string) {
	e.t.Helper()
	_, err := e.profiles.RegisterProfile(context.Background(), usecases.RegisterProfileCmd{
		AssociateId: id, ProfileContractSpec: usecases.ProfileContractSpec{HomeSite: home, Employment: "EMPLOYEE", ContractedWeeklyMinutes: 2400},
	})
	must(e.t, err)
}

func (e *senv) qualify(id, name, from, until string) {
	e.t.Helper()
	_, err := e.profiles.GrantQualification(context.Background(), usecases.GrantQualificationCmd{AssociateId: id, Qualification: name, ValidFrom: from, ValidUntil: until})
	must(e.t, err)
}

// policy sets the work rules of WH1: 10 hour shifts, 11 hours of rest, 40 hours a week, 5 days in a row, 7 days of notice.
func (e *senv) policy(adjust func(*usecases.SetWorkRulesCmd)) {
	e.t.Helper()
	cmd := usecases.SetWorkRulesCmd{Site: "WH1", MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 5, PublishNoticeDays: 7}
	adjust(&cmd)
	_, _, err := e.rules.SetWorkRules(context.Background(), cmd)
	must(e.t, err)
}

func (e *senv) assign(r usecases.ScheduleRef, who, shift, path string) (views.AssignedView, error) {
	return e.svc.AssignAssociate(context.Background(), usecases.AssignCmd{ScheduleRef: r, AssociateId: who, ScheduledShiftId: shift, IntendedPath: path})
}

func (e *senv) mustAssign(r usecases.ScheduleRef, who, shift string) views.AssignedView {
	e.t.Helper()
	v, err := e.assign(r, who, shift, "")
	must(e.t, err)
	return v
}

func (e *senv) publish(r usecases.ScheduleRef) (views.ScheduleView, error) {
	return e.svc.PublishSchedule(context.Background(), r)
}

// fingerprint is every schedule stored and every event appended: a refused command must leave it as it was.
func (e *senv) fingerprint() string {
	e.t.Helper()
	rows, err := e.store.Schedules().List(context.Background(), repository.ScheduleFilter{Limit: 10000})
	must(e.t, err)
	out := ""
	for _, r := range rows {
		sc, err := e.store.Schedules().Get(context.Background(), r.Key)
		must(e.t, err)
		out += fmt.Sprintf("%+v\n", sc.Snapshot())
	}
	return out + fmt.Sprint(e.store.EventNames())
}

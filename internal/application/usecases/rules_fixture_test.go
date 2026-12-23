package usecases_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// renv is a RulesService over the twin, with the clock counted.
type renv struct {
	t     *testing.T
	store *memory.Store
	clock *countingClock
	svc   *usecases.RulesService
}

func newRulesEnv(t *testing.T) *renv { return newRulesEnvWith(t, func(*usecases.RulesDeps) {}) }

// newRulesEnvWith is newRulesEnv with the ports adjusted: a failing double around the twin.
func newRulesEnvWith(t *testing.T, adjust func(*usecases.RulesDeps)) *renv {
	t.Helper()
	s := memory.NewStore()
	e := &renv{t: t, store: s, clock: &countingClock{FixedClock: memory.NewFixedClock(t0)}}
	deps := usecases.RulesDeps{Rules: s.RulePolicies(), UoW: s, Clock: e.clock, Events: s}
	adjust(&deps)
	e.svc = usecases.NewRulesService(deps)
	return e
}

// standardRules is a valid command for the site: 10 hour shifts, 11 hours rest, 48 hours a week.
func standardRules(site string) usecases.SetWorkRulesCmd {
	return usecases.SetWorkRulesCmd{Site: site, MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2880, MaxConsecutiveDays: 6, PublishNoticeDays: 14}
}

func (e *renv) set(cmd usecases.SetWorkRulesCmd) (views.WorkRulesView, bool) {
	e.t.Helper()
	v, created, err := e.svc.SetWorkRules(context.Background(), cmd)
	must(e.t, err)
	return v, created
}

// fingerprint is everything stored and appended: a refused command must leave it as it was.
func (e *renv) fingerprint() string {
	e.t.Helper()
	rows, err := e.store.RulePolicies().List(context.Background(), repository.RulePolicyFilter{Limit: 10000})
	must(e.t, err)
	out := ""
	for _, p := range rows {
		out += fmt.Sprintf("%+v\n", p.Snapshot())
	}
	return out + fmt.Sprint(e.store.EventNames())
}

// changedEvent returns the n-th appended event as a WorkRulePolicyChanged.
func (e *renv) changedEvent(n int) rules.WorkRulePolicyChanged {
	e.t.Helper()
	events := e.store.Appended()
	if n >= len(events) {
		e.t.Fatalf("event %d does not exist, %d appended", n, len(events))
	}
	ev, ok := events[n].(rules.WorkRulePolicyChanged)
	if !ok {
		e.t.Fatalf("event %d is %T, want WorkRulePolicyChanged", n, events[n])
	}
	return ev
}

// brokenRules fails the operations named in fail with errBoom and forwards the others.
type brokenRules struct {
	ports.RulePolicyRepo
	fail map[string]bool
}

func (b brokenRules) Save(ctx context.Context, p *rules.WorkRulePolicy, v int64) error {
	if b.fail["save"] {
		return errBoom
	}
	return b.RulePolicyRepo.Save(ctx, p, v)
}

func (b brokenRules) Get(ctx context.Context, s shared.SiteCode) (*rules.WorkRulePolicy, error) {
	if b.fail["get"] {
		return nil, errBoom
	}
	return b.RulePolicyRepo.Get(ctx, s)
}

func (b brokenRules) GetForUpdate(ctx context.Context, s shared.SiteCode) (*rules.WorkRulePolicy, error) {
	if b.fail["lock"] {
		return nil, errBoom
	}
	return b.RulePolicyRepo.GetForUpdate(ctx, s)
}

func (b brokenRules) List(ctx context.Context, f repository.RulePolicyFilter) ([]*rules.WorkRulePolicy, error) {
	if b.fail["list"] {
		return nil, errBoom
	}
	return b.RulePolicyRepo.List(ctx, f)
}

// existingRules answers the miss of GetForUpdate whatever is stored, as a repository does that has
// not seen a row another transaction is about to commit.
type hidingRules struct{ ports.RulePolicyRepo }

func (h hidingRules) GetForUpdate(context.Context, shared.SiteCode) (*rules.WorkRulePolicy, error) {
	return nil, fmt.Errorf("%w: hidden", ports.ErrNotFound)
}

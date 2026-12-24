package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// hidingOnceRules misses the first GetForUpdate whatever is stored, as a repository does that has not yet seen a row
// another transaction is about to commit, and then behaves: the second unit finds the winner's row.
type hidingOnceRules struct {
	ports.RulePolicyRepo
	hidden *int
}

func (h hidingOnceRules) GetForUpdate(ctx context.Context, site shared.SiteCode) (*rules.WorkRulePolicy, error) {
	if *h.hidden == 0 {
		*h.hidden++
		return nil, fmt.Errorf("%w: hidden", ports.ErrNotFound)
	}
	return h.RulePolicyRepo.GetForUpdate(ctx, site)
}

// racer is a service whose first read misses the policy the winner has just committed.
func racer(t *testing.T, winner *renv) *usecases.RulesService {
	t.Helper()
	hidden := 0
	return newRulesEnvWith(t, func(d *usecases.RulesDeps) {
		d.Rules = hidingOnceRules{RulePolicyRepo: winner.store.RulePolicies(), hidden: &hidden}
		d.UoW, d.Events = winner.store, winner.store
	}).svc
}

// A first definition that finds the row there after its check applies as a change over the winner's: a PUT is a
// full replacement and running after the winner is a valid order. The answer is 200 at version 2, and the event
// is the loser's.
func TestAFirstDefinitionLosingTheRaceIsAppliedAsAChange(t *testing.T) {
	e := newRulesEnv(t)
	e.set(standardRules("WH1"))
	loser := standardRules("WH1")
	loser.MaxShiftMinutes = 480
	v, created, err := racer(t, e).SetWorkRules(context.Background(), loser)
	if err != nil || created || v.Version != 2 || v.MaxShiftMinutes != 480 {
		t.Fatalf("view %+v created=%v err=%v, want a change at version 2 with a longest shift of 480", v, created, err)
	}
	if n := len(e.store.EventNames()); n != 2 {
		t.Fatalf("%d events, want the winner's and the loser's", n)
	}
	if ev := e.changedEvent(1); ev.Version != 2 || ev.Rules.MaxShiftMinutes != 480 {
		t.Fatalf("the loser's event = %+v", ev)
	}
}

// The loser that sent the very values the winner stored has nothing to change: 409 no-change, nothing raised.
func TestAFirstDefinitionLosingTheRaceWithTheWinnersValuesIsNoChange(t *testing.T) {
	e := newRulesEnv(t)
	e.set(standardRules("WH1"))
	before := e.fingerprint()
	_, created, err := racer(t, e).SetWorkRules(context.Background(), standardRules("WH1"))
	if !errors.Is(err, rules.ErrNoChange) || created {
		t.Fatalf("err = %v created = %v, want ErrNoChange", err, created)
	}
	if e.fingerprint() != before {
		t.Fatal("the loser changed the store")
	}
}

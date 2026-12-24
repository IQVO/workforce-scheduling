package repocontract

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
)

// A unit of work that fails after a save leaves no policy behind, and one that commits keeps it.
func rulesRollback(t *testing.T, e Env) {
	ctx := context.Background()
	boom := errors.New("boom")
	err := e.UoW.Do(ctx, func(ctx context.Context) error {
		must(t, e.Rules.Save(ctx, newPolicy(t, "WH1", policyRules(1)), 0))
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	if _, err := e.Rules.Get(ctx, "WH1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("the rolled-back policy is stored: %v", err)
	}
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		return e.Rules.Save(ctx, newPolicy(t, "WH1", policyRules(1)), 0)
	}))
	// A later unit that updates it and fails leaves it as the earlier unit committed it.
	err = e.UoW.Do(ctx, func(ctx context.Context) error {
		p, err := e.Rules.GetForUpdate(ctx, "WH1")
		must(t, err)
		must(t, p.Change(policyRules(30), created.Add(time.Hour)))
		must(t, e.Rules.Save(ctx, p, 1))
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	kept, err := e.Rules.Get(ctx, "WH1")
	must(t, err)
	if kept.Version() != 1 || kept.Rules() != policyRules(1) {
		t.Fatalf("the rolled-back update is stored: %+v", kept.Snapshot())
	}
}

// Writers racing to insert one site: exactly one wins, the rest are refused with ErrPolicyExists, and one
// row remains.
func rulesConcurrentSameSite(t *testing.T, e Env) {
	ctx := context.Background()
	candidates := make([]*rules.WorkRulePolicy, writers)
	for i := range candidates {
		candidates[i] = newPolicy(t, "WH1", policyRules(i))
	}
	errs := race(writers, func(i int) error {
		return e.UoW.Do(ctx, func(ctx context.Context) error { return e.Rules.Save(ctx, candidates[i], 0) })
	})
	if won := countWinners(t, errs, rules.ErrPolicyExists); won != 1 {
		t.Fatalf("%d writers won, want exactly 1", won)
	}
}

// Writers that all loaded version 1 and then save: one wins, the others get ErrConcurrentUpdate.
func rulesConcurrentStale(t *testing.T, e Env) {
	ctx := context.Background()
	savePolicy(t, e, newPolicy(t, "WH1", policyRules(0)))
	loaded := make([]*rules.WorkRulePolicy, writers)
	for i := range loaded {
		p, err := e.Rules.Get(ctx, "WH1")
		must(t, err)
		must(t, p.Change(policyRules(i+1), created.Add(time.Hour)))
		loaded[i] = p
	}
	errs := race(writers, func(i int) error { return e.Rules.Save(ctx, loaded[i], 1) })
	if won := countWinners(t, errs, rules.ErrConcurrentUpdate); won != 1 {
		t.Fatalf("%d writers won, want exactly 1", won)
	}
	if got, err := e.Rules.Get(ctx, "WH1"); err != nil || got.Version() != 2 {
		t.Fatalf("stored policy = %+v, %v; want version 2", got, err)
	}
}

// Writers that load the policy with GetForUpdate inside a unit of work are serialised: none is refused
// and each sees what the one before it saved.
func rulesConcurrentLocked(t *testing.T, e Env) {
	ctx := context.Background()
	savePolicy(t, e, newPolicy(t, "WH1", policyRules(0)))
	const n = 6
	errs := race(n, func(i int) error {
		return e.UoW.Do(ctx, func(ctx context.Context) error {
			p, err := e.Rules.GetForUpdate(ctx, "WH1")
			if err != nil {
				return err
			}
			loaded := int64(p.Version())
			if err := p.Change(policyRules(i+1), created.Add(time.Duration(i+1)*time.Minute)); err != nil {
				return err
			}
			return e.Rules.Save(ctx, p, loaded)
		})
	})
	for _, err := range errs {
		if err != nil {
			t.Fatalf("a locked update was refused: %v", err)
		}
	}
	if got, err := e.Rules.Get(ctx, "WH1"); err != nil || got.Version() != n+1 {
		t.Fatalf("final policy = %+v, %v; want version %d", got, err, n+1)
	}
}

//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// notAnAnswerOfTheStore is true for an error that is a storage failure: none of the answers the port gives for a
// state of the data (a miss, a stored site, a version that moved).
func notAnAnswerOfTheStore(err error) bool {
	return err != nil && !errors.Is(err, ports.ErrNotFound) && !errors.Is(err, rules.ErrPolicyExists) && !errors.Is(err, rules.ErrConcurrentUpdate)
}

// A store that cannot answer is an error of its own, never a miss, a stored site or a version that moved: the REST
// edge answers those with other statuses, and a client would act on the wrong one.
func TestStorageFailuresOfTheWorkRulesAreReturnedAsThemselves(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool := pgtest.NewPool(t)
	site, err := shared.NewSiteCode("WH1")
	if err != nil {
		t.Fatal(err)
	}
	p, err := rules.Define(site, rules.Rules{MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2880, MaxConsecutiveDays: 6, PublishNoticeDays: 14}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	repo := postgres.NewRulePolicyRepo(pool)
	if err := repo.Save(ctx, p, 0); err != nil {
		t.Fatal(err)
	}

	// a column the reader cannot scan: the list and the read fail, whatever the rows are (the checks that name the
	// column go first, a text column cannot be compared with a number)
	if _, err := pool.Exec(ctx, `ALTER TABLE work_rule_policies DROP CONSTRAINT work_rule_policies_max_shift_check,
		DROP CONSTRAINT work_rule_policies_weekly_holds_shift_check, DROP CONSTRAINT work_rule_policies_regular_shift_check`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE work_rule_policies ALTER COLUMN max_shift_minutes TYPE TEXT USING max_shift_minutes::text`); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.List(ctx, repository.RulePolicyFilter{Limit: 10}); !notAnAnswerOfTheStore(err) {
		t.Fatalf("List over a column it cannot scan = %v, want a storage failure", err)
	}
	if _, err := repo.Get(ctx, "WH1"); !notAnAnswerOfTheStore(err) {
		t.Fatalf("Get over a column it cannot scan = %v, want a storage failure", err)
	}

	// a pool that is closed: every operation fails as itself
	pool.Close()
	if err := repo.Save(ctx, p, 0); !notAnAnswerOfTheStore(err) {
		t.Fatalf("Save of a first policy on a closed pool = %v, want a storage failure", err)
	}
	if err := repo.Save(ctx, p, 1); !notAnAnswerOfTheStore(err) {
		t.Fatalf("Save of a change on a closed pool = %v, want a storage failure", err)
	}
	if _, err := repo.GetForUpdate(ctx, "WH1"); !notAnAnswerOfTheStore(err) {
		t.Fatalf("GetForUpdate on a closed pool = %v, want a storage failure", err)
	}
	if _, err := repo.List(ctx, repository.RulePolicyFilter{Limit: 10}); !notAnAnswerOfTheStore(err) {
		t.Fatalf("List on a closed pool = %v, want a storage failure", err)
	}
}

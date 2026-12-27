//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const coverageShift = "0194f3c2-7b1a-7c3e-8a5d-000000000001"

// Migration 0008 on its own: one step down removes the three tables and the index it adds to the assignments and gives
// back the one it replaced, and one step up brings them back with the partial indexes of the listings.
func TestMigration0008StepsDownAndUpWithoutTouchingTheRest(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	m, err := postgres.Migrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	conn, ctx := connect(t, dsn)
	// changed because: migrations 0009 to 0013 sit on top of 0008, so six steps undo 0008 (the evaluated coverage, the regular shift, the flex offers, the time off and the adherence first).
	if err := m.Steps(-6); err != nil {
		t.Fatalf("six steps down: %v", err)
	}
	for _, table := range []string{"labour_plan_requirements", "coverage", "consumed_events"} {
		if tableExists(ctx, t, conn, table) {
			t.Fatalf("%s survived its down migration", table)
		}
	}
	for _, table := range []string{"work_schedules", "work_schedule_assignments", "scheduled_shifts"} {
		if !tableExists(ctx, t, conn, table) {
			t.Fatalf("%s was dropped by the down migration of 0008", table)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("one step up: %v", err)
	}
	for index, want := range map[string]string{
		"labour_plan_requirements_unmatched":   "(site, shift_id, path_id) WHERE (scheduled_shift_id IS NULL)",
		"labour_plan_requirements_scheduled":   "(scheduled_shift_id, path_id) WHERE (scheduled_shift_id IS NOT NULL)",
		"coverage_open":                        "(site, scheduled_shift_id, path_id) WHERE (gap_heads > 0)",
		"work_schedule_assignments_shift_path": "(scheduled_shift_id, intended_path)",
	} {
		var def string
		if err := conn.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = $1`, index).Scan(&def); err != nil || !strings.HasSuffix(def, want) {
			t.Fatalf("index %s = %q, %v; want it to end with %s", index, def, err, want)
		}
	}
}

// The tables refuse what the domain would: a gap that is not the shortfall, a plan with no version, a source nobody
// knows, a key of no bytes.
func TestTheCoverageTablesRefuseWhatTheDomainRefuses(t *testing.T) {
	conn, ctx := connect(t, pgtest.URL(t))
	good := `INSERT INTO coverage (scheduled_shift_id, path_id, site, required_heads, required_version, published_heads, draft_heads, gap_heads, site_mismatch, version, updated_at)
		VALUES ('` + coverageShift + `', 'P', 'S', %s, now())`
	for name, values := range map[string]string{
		"a gap that is not the shortfall": `5, 1, 2, 0, 9, false, 1`,
		"a required head without a plan":  `5, 0, 0, 0, 5, false, 1`,
		"a negative published count":      `0, 0, -1, 0, 0, false, 1`,
		"a version of zero":               `0, 0, 0, 0, 0, false, 0`,
	} {
		sql := strings.Replace(good, `%s`, values, 1)
		if _, err := conn.Exec(ctx, sql); err == nil {
			t.Errorf("%s: the coverage table took it", name)
		}
	}
	plan := `INSERT INTO labour_plan_requirements (site, shift_id, path_id, planned_heads, hours, heads_source, version, received_at) VALUES ($1, $2, $3, $4, $5, $6, $7, now())`
	for name, args := range map[string][]any{
		"a source nobody knows": {"S", "H", "P", 1, 8.0, "guess", 1},
		"no version":            {"S", "H", "P", 1, 8.0, "request", 0},
		"no hours":              {"S", "H", "P", 1, 0.0, "request", 1},
		"a key of no bytes":     {"", "H", "P", 1, 8.0, "request", 1},
		"negative heads":        {"S", "H", "P", -1, 8.0, "request", 1},
	} {
		if _, err := conn.Exec(ctx, plan, args...); err == nil {
			t.Errorf("%s: the plan table took it", name)
		}
	}
}

// A write the data itself makes impossible is the store's refusal (a consumer parks the message at once); a store that
// cannot be reached is not, and the message is retried instead.
func TestTheStoreSaysWhichFailuresAreTheDatas(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	repo := postgres.NewRequirementRepo(pool)
	req := coverage.Requirement{
		Key:            coverage.PlanKey{Site: "WH1", ShiftId: "AM", Path: "PICK"},
		ScheduledShift: coverageShift, PlannedHeads: 1, Hours: 8, HeadsSource: coverage.SourceRequest, Version: 1,
	}
	if _, err := repo.Save(ctx, req, time.Now()); err != nil {
		t.Fatal(err)
	}
	req.Version, req.Hours = 2, -1 // the check of the hours refuses it: class 23
	if _, err := repo.Save(ctx, req, time.Now()); !errors.Is(err, ports.ErrStoreRejected) {
		t.Fatalf("a value the table refuses = %v, want ErrStoreRejected", err)
	}
	req.Hours = 8
	req.Key.ShiftId = "A\x00B" // a NUL byte in a text value: class 22 (data exception)
	if _, err := repo.Save(ctx, req, time.Now()); !errors.Is(err, ports.ErrStoreRejected) {
		t.Fatalf("a value the database cannot hold = %v, want ErrStoreRejected", err)
	}
	req.Key.ShiftId = "AM"
	pool.Close()
	req.PlannedHeads = 1
	if _, err := repo.Save(ctx, req, time.Now()); err == nil || errors.Is(err, ports.ErrStoreRejected) {
		t.Fatalf("a closed pool = %v: it is the environment's failure, not the data's", err)
	}
}

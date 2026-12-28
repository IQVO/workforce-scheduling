//go:build integration

package analyticsstore_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// Migration 0002 on its own: the rows of 0001 survive it (the new columns read 0 and NULL, the figure of nothing), one step down
// takes the columns and the two tables away and keeps the rows, and one step up brings them back.
func TestMigration0002AddsAndRemovesTheOvertimeColumnsAndTablesKeepingTheRows(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	m, err := analyticsstore.Migrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	if err := m.Migrate(1); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pool, err := analyticsstore.NewPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `INSERT INTO kpi_assignments (scheduled_shift_id, associate_ref, present, shift_start, assign_version) VALUES ($1, md5('x'), true, now(), 1)`, shiftA.String()); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(2); err != nil {
		t.Fatal(err)
	}
	var minutes int
	var regular *int
	if err := pool.QueryRow(ctx, `SELECT shift_minutes, regular_minutes FROM kpi_assignments`).Scan(&minutes, &regular); err != nil || minutes != 0 || regular != nil {
		t.Fatalf("a row from before the columns reads %d, %v, %v", minutes, regular, err)
	}
	if err := m.Migrate(1); err != nil {
		t.Fatal(err)
	}
	var rows, tables int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM kpi_assignments`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("the down step lost the row: %d, %v", rows, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_name IN ('kpi_work_rules', 'kpi_coverage_gaps')`).Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("the down step left %d of its tables, %v", tables, err)
	}
	if err := m.Migrate(2); err != nil {
		t.Fatalf("up again: %v", err)
	}
}

// The tables hold the domain's rules: a regular shift is NULL or from 60 to 960, a shift is at most 960 minutes, and a work rule
// of a regular shift of 0 is stored as none, never as a zero.
func TestTheOvertimeColumnsRefuseWhatTheDomainRefuses(t *testing.T) {
	db := newAnalyticalDB(t)
	ctx := context.Background()
	refused := func(name, sql string, args ...any) {
		t.Helper()
		_, err := db.writer.Exec(ctx, sql, args...)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Errorf("%s = %v, want a check violation", name, err)
		}
	}
	const assignment = `INSERT INTO kpi_assignments (scheduled_shift_id, associate_ref, shift_minutes, regular_minutes) VALUES ($1, md5($2), $3, $4)`
	refused("a regular shift of 59", assignment, shiftA.String(), "a", 480, 59)
	refused("a regular shift of 961", assignment, shiftA.String(), "b", 480, 961)
	refused("a shift of 961 minutes", assignment, shiftA.String(), "c", 961, 480)
	refused("a negative shift", assignment, shiftA.String(), "d", -1, 480)
	refused("a work rule of 20", `INSERT INTO kpi_work_rules (site, regular_shift_minutes, version) VALUES ('WH1', 20, 1)`)
	refused("a work rule at version 0", `INSERT INTO kpi_work_rules (site, regular_shift_minutes, version) VALUES ('WH1', 480, 0)`)
	refused("a negative gap", `INSERT INTO kpi_coverage_gaps (scheduled_shift_id, path_id, site, gap_heads, version) VALUES ('a', 'b', 'c', -1, 1)`)
	if _, err := db.writer.Exec(ctx, assignment, shiftA.String(), "ok", 960, 960); err != nil {
		t.Errorf("the edges are accepted: %v", err)
	}
}

// A work rule of 0 (a policy that defines none) replaces a threshold and is stored as NULL; an older one never does.
func TestAPolicyThatDefinesNoRegularShiftIsStoredAsNoneAndOnlyByAHigherVersion(t *testing.T) {
	db := newAnalyticalDB(t)
	p := analyticsstore.NewProjection(db.writer)
	apply := func(id string, f kpi.Fact) {
		t.Helper()
		if _, err := p.Apply(context.Background(), ev(id), f); err != nil {
			t.Fatal(err)
		}
	}
	read := func() (regular *int, version int64) {
		t.Helper()
		if err := db.writer.QueryRow(context.Background(), `SELECT regular_shift_minutes, version FROM kpi_work_rules WHERE site = 'WH1'`).Scan(&regular, &version); err != nil {
			t.Fatal(err)
		}
		return regular, version
	}
	apply("r1", kpi.WorkRuleFact{Site: "WH1", Regular: 480, Version: 1})
	apply("r0", kpi.WorkRuleFact{Site: "WH1", Regular: 0, Version: 3})
	if r, v := read(); r != nil || v != 3 {
		t.Fatalf("after a policy without one: %v at %d", r, v)
	}
	apply("r2", kpi.WorkRuleFact{Site: "WH1", Regular: 600, Version: 2}) // older, late
	if r, v := read(); r != nil || v != 3 {
		t.Fatalf("an older policy took over: %v at %d", r, v)
	}
}

// Assigners and policy changes at once: no assignment ever holds a threshold that no policy of the site ever had, and the policy
// ends at its highest version.
func TestAssignmentsProjectedWhilePoliciesChangeNeverHoldAThresholdNoPolicyHad(t *testing.T) {
	db := newAnalyticalDB(t)
	p := analyticsstore.NewProjection(db.writer)
	ctx := context.Background()
	projectPoliciesAndAssignmentsAtOnce(t, p)
	rows, err := db.writer.Query(ctx, `SELECT DISTINCT regular_minutes FROM kpi_assignments`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var r *int
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		if r != nil && (*r < 420 || *r > 720 || *r%60 != 0) {
			t.Errorf("an assignment holds a threshold of %d that no policy of the site had", *r)
		}
	}
	var version int64
	if err := db.writer.QueryRow(ctx, `SELECT version FROM kpi_work_rules WHERE site = 'WH1'`).Scan(&version); err != nil || version != 6 {
		t.Fatalf("the policy ends at version %d, %v", version, err)
	}
}

// projectPoliciesAndAssignmentsAtOnce applies six versions of a policy and forty assignments of one shift from two goroutines.
func projectPoliciesAndAssignmentsAtOnce(t *testing.T, p *analyticsstore.Projection) {
	t.Helper()
	ctx := context.Background()
	start := time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for v := 1; v <= 6; v++ {
			if _, err := p.Apply(ctx, ev(fmt.Sprintf("rule-%d", v)), kpi.WorkRuleFact{Site: "WH1", Regular: 360 + 60*v, Version: int64(v)}); err != nil {
				errs <- err
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 40 {
			f := kpi.AssignmentFact{Site: "WH1", Shift: shiftA, Associate: shared.AssociateId(fmt.Sprintf("A-%d", i%4)), Present: true, Start: start, End: start.Add(10 * time.Hour), Version: int64(i + 1)}
			if _, err := p.Apply(ctx, ev(fmt.Sprintf("asg-%d", i)), f); err != nil {
				errs <- err
			}
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

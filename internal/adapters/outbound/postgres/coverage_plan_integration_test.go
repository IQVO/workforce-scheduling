//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// coverageRecorder keeps the SQL and the arguments of the last statement that matches what it was told to look for, so
// the plan of the real statement can be read back.
type coverageRecorder struct {
	queryRecorder
	match string
}

func (r *coverageRecorder) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, r.match) {
		r.mu.Lock()
		r.sql, r.args = data.SQL, append([]any(nil), data.Args...)
		r.mu.Unlock()
	}
	return ctx
}

// load fills the tables with the volume of a large estate: 500,000 assignments to 50,000 shifts (a published schedule
// of one site and a draft of another), 50,000 coverage rows over 1,000 paths and 50 sites, and as many plans, some
// of them legacy. The double-booking constraint is dropped to make the load quick: it is not in any plan under test.
func load(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for _, sql := range []string{
		`ALTER TABLE work_schedule_assignments DROP CONSTRAINT work_schedule_assignments_no_double_booking`,
		`INSERT INTO work_schedules (site, from_date, to_date, status, version, late_changes, opened_at, updated_at, published_at) VALUES
			('WH1', '2026-01-01', '2026-02-11', 'PUBLISHED', 2, 0, now(), now(), now()), ('WH2', '2026-01-01', '2026-02-11', 'DRAFT', 1, 0, now(), now(), NULL)`,
		`INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, intended_path, shift_date, shift_start, shift_end)
			SELECT CASE WHEN n % 2 = 0 THEN 'WH1' ELSE 'WH2' END, DATE '2026-01-01', DATE '2026-02-11', 'A' || n,
				('0194f3c2-7b1a-7c3e-8a5d-' || lpad(to_hex(n / 10), 12, '0'))::uuid, 'P' || (n % 1000), DATE '2026-01-05',
				TIMESTAMPTZ '2026-01-05 08:00+00', TIMESTAMPTZ '2026-01-05 16:00+00'
			FROM generate_series(0, 499999) AS n`,
		`INSERT INTO coverage (scheduled_shift_id, path_id, site, required_heads, required_version, published_heads, draft_heads, gap_heads, site_mismatch, last_gap_announced, version, updated_at)
			SELECT ('0194f3c2-7b1a-7c3e-8a5d-' || lpad(to_hex(n), 12, '0'))::uuid, 'P' || (n % 1000), 'S' || (n % 50), 5, 1, CASE WHEN n % 50 = 0 THEN 0 ELSE 5 END, 0,
				CASE WHEN n % 50 = 0 THEN 5 ELSE 0 END, false, NULL, 1, now() FROM generate_series(0, 49999) AS n`,
		`INSERT INTO labour_plan_requirements (site, shift_id, path_id, scheduled_shift_id, planned_heads, hours, shift_start, heads_source, version, received_at)
			SELECT 'S' || (n % 50), 'SH' || n, 'P' || (n % 1000), CASE WHEN n % 10 = 0 THEN NULL ELSE ('0194f3c2-7b1a-7c3e-8a5d-' || lpad(to_hex(n), 12, '0'))::uuid END,
				5, 8, NULL, 'request', 1, now() FROM generate_series(0, 49999) AS n`,
		`ANALYZE work_schedules`, `ANALYZE work_schedule_assignments`, `ANALYZE coverage`, `ANALYZE labour_plan_requirements`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%.80s: %v", sql, err)
		}
	}
}

// With 50,000 coverage rows and 500,000 assignments, no statement of the recompute and no filter of the listings reads
// a whole table: the recompute counts through the (shift, path) index of the assignments and finds the plan through
// its index; each listing filter is served by an index on the coverage.
func TestNoCoverageStatementReadsAWholeTable(t *testing.T) {
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(pgtest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	rec := &coverageRecorder{}
	cfg.ConnConfig.Tracer = rec
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	load(ctx, t, pool)
	hot := func(text string) bool {
		for _, rel := range []string{"work_schedule_assignments", "coverage", "labour_plan_requirements"} {
			if strings.Contains(text, "Seq Scan on "+rel) {
				return true
			}
		}
		return false
	}
	shift := coverage.Key{Shift: shared.ScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-000000000007"), Path: "P7"}
	rec.match = "UPDATE coverage c SET"
	if _, err := postgres.NewCoverageProjector(pool).Refresh(ctx, []coverage.Target{{Key: shift, Site: "S7"}}, now); err != nil {
		t.Fatal(err)
	}
	sql, args := rec.last()
	if sql == "" {
		t.Fatal("the recompute statement was not seen")
	}
	if text := explain(ctx, t, pool, sql, args); hot(text) {
		t.Fatalf("the recompute reads a whole table:\n%s", text)
	}
	reader := postgres.NewCoverageReader(pool)
	assertListingPlans(ctx, t, pool, rec, reader, shift)
	rec.match = "FROM labour_plan_requirements WHERE scheduled_shift_id IS NULL"
	if _, err := reader.Unmatched(ctx, repository.UnmatchedFilter{Limit: 20}); err != nil {
		t.Fatal(err)
	}
	if sql, args := rec.last(); sql == "" || strings.Contains(explain(ctx, t, pool, sql, args), "Seq Scan on labour_plan_requirements") {
		t.Fatalf("the unmatched listing reads the whole table: %s", sql)
	}
}

// assertListingPlans lists with every filter and reads the plan of the statement the reader sent: an index serves the
// filter, no whole table is read, and an index that delivers the order is not sorted again.
func assertListingPlans(ctx context.Context, t *testing.T, pool *pgxpool.Pool, rec *coverageRecorder, reader *postgres.CoverageReader, shift coverage.Key) {
	t.Helper()
	after := &repository.CoveragePosition{Site: "S3", Key: shift}
	rec.match = "FROM coverage"
	for name, c := range map[string]struct {
		f     repository.CoverageFilter
		index string // the index that serves the filter and delivers the order, so nothing is sorted
	}{
		"by site":             {repository.CoverageFilter{Site: "S3", Limit: 20}, "coverage_by_site"},
		"by path":             {repository.CoverageFilter{Path: "P7", Limit: 20}, "coverage_by_path"},
		"by shift":            {repository.CoverageFilter{Shift: shift.Shift, Limit: 20}, "coverage_pkey"},
		"open gaps":           {repository.CoverageFilter{Gap: repository.GapOpen, Limit: 20}, "coverage_open"},
		"open gaps of a site": {repository.CoverageFilter{Site: "S0", Gap: repository.GapOpen, Limit: 20}, "coverage_open"},
		"a site after a key":  {repository.CoverageFilter{Site: "S3", After: after, Limit: 20}, "coverage_by_site"},
		"the first page":      {repository.CoverageFilter{Limit: 20}, "coverage_by_site"},
	} {
		rec.sql = ""
		if _, err := reader.List(ctx, c.f); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		sql, args := rec.last()
		text := explain(ctx, t, pool, sql, args)
		if sql == "" || strings.Contains(text, "Seq Scan on coverage") || !strings.Contains(text, "using "+c.index+" on coverage") && !strings.Contains(text, "Bitmap Index Scan on "+c.index) {
			t.Fatalf("%s: the listing does not read %s:\n%s\nfor %s", name, c.index, text, sql)
		}
		if name != "by shift" && strings.Contains(text, "Sort") && !strings.Contains(text, "Bitmap") {
			t.Fatalf("%s: the listing sorts what the index already delivers in order:\n%s", name, text)
		}
	}
}

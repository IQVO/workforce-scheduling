//go:build integration

package analyticsstore_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// sqlTap is a pgx tracer that remembers every statement and its arguments the pool sent, so a test can plan the statement the
// repository really sends, and count them.
type sqlTap struct {
	mu   sync.Mutex
	sqls []string
	args [][]any
}

func (s *sqlTap) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	s.mu.Lock()
	s.sqls, s.args = append(s.sqls, d.SQL), append(s.args, d.Args)
	s.mu.Unlock()
	return ctx
}

func (s *sqlTap) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (s *sqlTap) mark() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sqls)
}

// since returns the statements sent after the mark.
func (s *sqlTap) since(mark int) ([]string, [][]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sqls[mark:]...), append([][]any(nil), s.args[mark:]...)
}

// tapped opens a pool over the database with the tap as its tracer.
func tapped(t *testing.T, dsn string, readOnly bool) (*pgxpool.Pool, *sqlTap) {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	tap := &sqlTap{}
	cfg.ConnConfig.Tracer = tap
	if readOnly {
		cfg.ConnConfig.RuntimeParams = map[string]string{"default_transaction_read_only": "on"}
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, tap
}

// seedScale fills the analytical database the way a year of a large estate would: 20 sites of 5,000 shifts over 1,000 days,
// three paths and five assignments each, 100,000 late changes and flex offers, and ONE MILLION applied events. Site S07 is one
// in twenty, and a report asks for a week of it.
func seedScale(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO kpi_shifts SELECT format('0194f3c2-7b1a-7c3e-8a5d-%s', lpad(to_hex(g), 12, '0')), 'S' || lpad((g % 20)::text, 2, '0'),
			date '2025-01-01' + ((g / 20) % 1000), 'C' || ((g / 20) / 1000), g % 97 = 0, 1 FROM generate_series(1, 100000) g`,
		`INSERT INTO kpi_coverage SELECT format('0194f3c2-7b1a-7c3e-8a5d-%s', lpad(to_hex(g), 12, '0')), 'P' || p, 'S' || lpad((g % 20)::text, 2, '0'), 10, 6 + (g % 7), 1
			FROM generate_series(1, 100000) g, generate_series(0, 2) p`,
		`INSERT INTO kpi_assignments SELECT format('0194f3c2-7b1a-7c3e-8a5d-%s', lpad(to_hex(g), 12, '0')), md5(g::text || '-' || a), true,
			timestamptz '2025-01-01' + ((g / 20) % 1000) * interval '1 day' + interval '6 hours', 2,
			CASE WHEN (g + a) % 11 = 0 THEN 'no_show' WHEN (g + a) % 7 = 0 THEN 'late' END, CASE WHEN (g + a) % 11 = 0 OR (g + a) % 7 = 0 THEN 3 ELSE 0 END,
			360 + 60 * ((g + a) % 6), CASE WHEN g % 5 = 0 THEN NULL ELSE 420 + 60 * (g % 2) END
			FROM generate_series(1, 100000) g, generate_series(0, 4) a`,
		`INSERT INTO kpi_work_rules SELECT 'S' || lpad(g::text, 2, '0'), CASE WHEN g % 4 = 0 THEN NULL ELSE 480 END, 3 FROM generate_series(0, 19) g`,
		`INSERT INTO kpi_coverage_gaps SELECT format('0194f3c2-7b1a-7c3e-8a5d-%s', lpad(to_hex(g), 12, '0')), 'P' || p, 'S' || lpad((g % 20)::text, 2, '0'), p, 2
			FROM generate_series(1, 100000) g, generate_series(0, 2) p`,
		`INSERT INTO kpi_late_changes SELECT 'late-' || g, format('0194f3c2-7b1a-7c3e-8a5d-%s', lpad(to_hex(1 + g % 100000), 12, '0')), CASE WHEN g % 2 = 0 THEN 'added' ELSE 'removed' END
			FROM generate_series(1, 100000) g`,
		`INSERT INTO kpi_flex_offers SELECT 'offer-' || g, 'S' || lpad(((1 + g % 100000) % 20)::text, 2, '0'), format('0194f3c2-7b1a-7c3e-8a5d-%s', lpad(to_hex(1 + g % 100000), 12, '0')),
			'P' || (g % 3), CASE WHEN g % 4 = 0 THEN 'VTO' ELSE 'VET' END, 3, g % 4, CASE WHEN g % 3 = 0 THEN 'FILLED' END, 2 FROM generate_series(1, 100000) g`,
		`INSERT INTO kpi_consumed_events (event_id, event_type, event_time) SELECT 'ev-' || g, 'com.warehouse.wms.workforce-scheduling.shift.ShiftScheduled', timestamptz '2025-01-01' + g * interval '30 seconds' FROM generate_series(1, 1000000) g`,
		`ANALYZE`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("seed: %v\n%s", err, q)
		}
	}
}

func planOf(t *testing.T, pool *pgxpool.Pool, sql string, args []any) string {
	t.Helper()
	rows, err := pool.Query(context.Background(), "EXPLAIN "+sql, args...)
	if err != nil {
		t.Fatalf("EXPLAIN %s: %v", sql, err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			t.Fatal(err)
		}
		b.WriteString(l + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// Every report query the repository sends, planned from the statement it really sends over a million events and a year of a
// large estate: no plan reads a table whole, each report is ONE statement, and the statement count does not grow with the data.
func TestEveryReportIsOneStatementPlannedWithoutASeqScanAtAMillionEvents(t *testing.T) {
	db := newAnalyticalDB(t)
	seedScale(t, db.writer)
	pool, tap := tapped(t, db.dsn, true)
	r := analyticsstore.NewReader(pool)
	w, err := kpi.NewWindow(shared.LocalDate{Year: 2025, Month: 6, Day: 2}, shared.LocalDate{Year: 2025, Month: 6, Day: 8})
	if err != nil {
		t.Fatal(err)
	}
	f := repository.KPIFilter{Site: "S07", Window: w, Limit: 101, AsOf: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	paged := f
	paged.After = repository.KPICursor{Date: shared.LocalDate{Year: 2025, Month: 6, Day: 4}, Key: "P1"}
	ctx := context.Background()
	for name, call := range map[string]func() (int, error){
		"coverage":        func() (int, error) { v, err := r.Coverage(ctx, f); return len(v), err },
		"coverage page 2": func() (int, error) { v, err := r.Coverage(ctx, paged); return len(v), err },
		"stability":       func() (int, error) { v, err := r.Stability(ctx, f); return len(v), err },
		"adherence":       func() (int, error) { v, err := r.Adherence(ctx, f); return len(v), err },
		"adherence page 2": func() (int, error) {
			p := paged
			p.After.Key = "C0"
			v, err := r.Adherence(ctx, p)
			return len(v), err
		},
		"flex":           func() (int, error) { v, err := r.Flex(ctx, f); return len(v), err },
		"overtime days":  func() (int, error) { v, err := r.OvertimeDays(ctx, f); return len(v), err },
		"overtime weeks": func() (int, error) { v, err := r.OvertimeWeeks(ctx, f); return len(v), err },
		"overtime days page 2": func() (int, error) {
			p := f
			p.After = repository.KPICursor{Date: shared.LocalDate{Year: 2025, Month: 6, Day: 4}}
			v, err := r.OvertimeDays(ctx, p)
			return len(v), err
		},
		"overtime weeks page 2": func() (int, error) {
			p := f
			p.After = repository.KPICursor{Date: shared.LocalDate{Year: 2025, Month: 5, Day: 26}}
			v, err := r.OvertimeWeeks(ctx, p)
			return len(v), err
		},
		"summary": func() (int, error) {
			_, err := r.Summary(ctx, f)
			return 1, err
		},
		"last event": func() (int, error) {
			_, known, err := r.LastEvent(ctx)
			if !known {
				t.Error("a million events and none is the last")
			}
			return 1, err
		},
	} {
		mark := tap.mark()
		n, err := call()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if n == 0 {
			t.Errorf("%s answered no rows: the data does not reach what the plan is judged on", name)
		}
		sqls, args := tap.since(mark)
		if len(sqls) != 1 {
			t.Fatalf("%s sent %d statements, want exactly 1", name, len(sqls))
		}
		plan := planOf(t, db.writer, sqls[0], args[0])
		if scans := wholeTableScans(plan); len(scans) > 0 {
			t.Errorf("%s reads a table whole (%v):\n%s\n%s", name, scans, sqls[0], plan)
		}
	}
}

// wholeTableScans are the lines of a plan that read a table whole. The one table that may be read whole is the work rules of the
// sites: one row per site, a handful in all, which no index can beat (the planner is right to scan it). Every other table is
// big, and a scan of it is the plan the sensor exists to catch.
func wholeTableScans(plan string) []string {
	var out []string
	for _, line := range strings.Split(plan, "\n") {
		if strings.Contains(line, "Seq Scan") && !strings.Contains(line, "Seq Scan on kpi_work_rules ") {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

func TestOnlyTheWorkRulesOfTheSitesMayBeReadWhole(t *testing.T) {
	plan := "Nested Loop\n  InitPlan 2\n    ->  Seq Scan on kpi_work_rules  (cost=0.00..1.25 rows=1 width=0)\n      Filter: (site = 'S07'::text)\n"
	if got := wholeTableScans(plan); len(got) != 0 {
		t.Errorf("the work rules of the sites were reported: %v", got)
	}
	for _, big := range []string{"kpi_assignments", "kpi_shifts", "kpi_consumed_events", "kpi_work_rules_archive"} {
		if got := wholeTableScans(plan + "    ->  Seq Scan on " + big + "  (cost=0.00..9.00 rows=1 width=0)\n"); len(got) != 1 {
			t.Errorf("a scan of %s was not reported: %v", big, got)
		}
	}
}

// The statements one event costs the projector are a constant of its kind, not a function of what the database holds.
func TestApplyingAnEventCostsAFixedNumberOfStatementsWhateverTheDatabaseHolds(t *testing.T) {
	small, big := newAnalyticalDB(t), newAnalyticalDB(t)
	seedScale(t, big.writer)
	start := time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC)
	facts := map[string]kpi.Fact{
		"shift":      kpi.ShiftFact{Shift: shiftA, Site: "S07", Date: day, Code: "S1", Version: 9},
		"coverage":   kpi.CoverageFact{Site: "S07", Shift: shiftA, Path: "P1", Required: 4, Published: 2, Version: 9},
		"assignment": kpi.AssignmentFact{Site: "S07", Shift: shiftA, Associate: "A-1", Present: true, Start: start, End: start.Add(8 * time.Hour), Version: 9},
		"late":       kpi.AssignmentFact{Site: "S07", Shift: shiftA, Associate: "A-1", Present: true, Late: true, Start: start, End: start.Add(8 * time.Hour), Version: 10},
		"gap":        kpi.GapFact{Site: "S07", Shift: shiftA, Path: "P1", Gap: 2, Version: 9},
		"rule":       kpi.WorkRuleFact{Site: "S07", Regular: 480, Version: 9},
		"miss":       kpi.MissFact{Site: "S07", Shift: shiftA, Associate: "A-1", Outcome: kpi.OutcomeLate, Version: 9},
		"offer":      kpi.OfferFact{Site: "S07", Offer: "x-1", Shift: shiftA, Path: "P1", Kind: kpi.KindVET, Offered: 2, Version: 9},
	}
	counts := map[string][2]int{}
	for i, db := range []analyticalDB{small, big} {
		pool, tap := tapped(t, db.dsn, false)
		p := analyticsstore.NewProjection(pool)
		for name, f := range facts {
			mark := tap.mark()
			if _, err := p.Apply(context.Background(), ev("probe-"+name), f); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			sqls, _ := tap.since(mark)
			c := counts[name]
			c[i] = len(sqls)
			counts[name] = c
		}
	}
	for name, c := range counts {
		if c[0] != c[1] || c[0] < 3 || c[0] > 5 {
			t.Errorf("%s: %d statements on a small database and %d on a large one; want the same, from a claim in one transaction to a late change: 3 to 5", name, c[0], c[1])
		}
	}
	if counts["late"][0] != counts["assignment"][0]+1 {
		t.Errorf("a late change costs %d statements and an assignment %d: it is one more (its own row)", counts["late"][0], counts["assignment"][0])
	}
}

//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// proposalTap is a pgx tracer that remembers every statement and its arguments the pool sent, so a test plans the statement the
// repository really sends and not one written beside it, and counts them.
type proposalTap struct {
	mu   sync.Mutex
	sqls []string
	args [][]any
}

func (s *proposalTap) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	s.mu.Lock()
	s.sqls, s.args = append(s.sqls, d.SQL), append(s.args, d.Args)
	s.mu.Unlock()
	return ctx
}

func (s *proposalTap) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (s *proposalTap) reset() {
	s.mu.Lock()
	s.sqls, s.args = nil, nil
	s.mu.Unlock()
}

func (s *proposalTap) statements() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sqls...)
}

func (s *proposalTap) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sqls)
}

// last returns the last statement that holds the text, with its arguments.
func (s *proposalTap) last(text string) (string, []any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.sqls) - 1; i >= 0; i-- {
		if strings.Contains(s.sqls[i], text) {
			return s.sqls[i], s.args[i]
		}
	}
	return "", nil
}

// tappedProposalPool is a pool over a migrated database that holds a site of `associates` associates, 90% of the 50,000 rows
// of work_profiles being the site's, 5,000 scheduled shifts with two coverage rows each and 1,500 weekly schedules; every table
// is analysed, as a database that has run for a while is.
func tappedProposalPool(t *testing.T, associates, shifts int) (*pgxpool.Pool, *proposalTap) {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(pgtest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	tap := &proposalTap{}
	cfg.ConnConfig.Tracer = tap
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ctx := context.Background()
	for _, stmt := range []string{
		fmt.Sprintf(`INSERT INTO work_profiles (associate_id, home_site, employment, contracted_weekly_minutes, version, registered_at, updated_at)
			SELECT 'A' || lpad(g::text, 6, '0'), CASE WHEN g <= %d THEN 'WH1' WHEN g %% 2 = 0 THEN 'WH2' ELSE 'WH3' END, 'EMPLOYEE', 2400, 1, timestamptz '2026-12-01', timestamptz '2026-12-01'
			FROM generate_series(1, 50000) g`, associates),
		`INSERT INTO work_profile_qualifications (associate_id, name, valid_from, valid_until)
			SELECT 'A' || lpad(g::text, 6, '0'), q.name, date '2026-01-01', CASE WHEN g % 11 = 0 THEN date '2027-01-02' END
			FROM generate_series(1, 50000) g CROSS JOIN LATERAL (VALUES ('PICK', g % 5 <> 0), ('PACK', g % 3 = 0), ('FORKLIFT', g % 1000 = 0)) q(name, held) WHERE q.held`,
		fmt.Sprintf(`INSERT INTO scheduled_shifts (id, site, shift_date, code, start_at, end_at, start_offset_seconds, end_offset_seconds, status, cancel_reason, pattern_version, version)
			SELECT ('0194f3c2-7b1a-7c3e-8a5d-' || lpad(to_hex(g), 12, '0'))::uuid, CASE WHEN g %% 10 < 9 THEN 'WH1' ELSE 'WH2' END, date '2027-01-01' + (g %% 90),
			       'S' || g, timestamptz '2027-01-01 08:00+00' + (g %% 90) * interval '1 day', timestamptz '2027-01-01 16:00+00' + (g %% 90) * interval '1 day', 0, 0,
			       CASE WHEN g %% 50 = 0 THEN 'CANCELLED' ELSE 'SCHEDULED' END, CASE WHEN g %% 50 = 0 THEN 'WEATHER' ELSE '' END, 0, 1
			FROM generate_series(1, %d) g`, shifts),
		`INSERT INTO coverage (scheduled_shift_id, path_id, site, required_heads, required_version, published_heads, draft_heads, gap_heads, site_mismatch, version, updated_at)
			SELECT s.id, p.path, s.site, p.required, 1, p.published, p.draft, GREATEST(0, p.required - p.published), false, 1, timestamptz '2026-12-01'
			FROM scheduled_shifts s CROSS JOIN LATERAL (VALUES ('PICK', 3, 1, 1), ('PACK', 2, 2, 0)) p(path, required, published, draft)`,
		`INSERT INTO work_schedules (site, from_date, to_date, status, version, late_changes, opened_at, updated_at)
			SELECT s.site, date '2027-01-04' + w * 7, date '2027-01-10' + w * 7, 'DRAFT', 1, 0, timestamptz '2026-12-01', timestamptz '2026-12-01'
			FROM (VALUES ('WH1'), ('WH2'), ('WH3')) s(site) CROSS JOIN generate_series(0, 499) w`,
		fmt.Sprintf(`INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, intended_path, shift_date, shift_start, shift_end)
			SELECT 'WH1', date '2027-01-04', date '2027-01-10', 'A' || lpad(g::text, 6, '0'), ('0194f3c2-7b1a-7c3e-8a5d-' || lpad(to_hex(g * 4 + k), 12, '0'))::uuid, 'PICK',
			       date '2027-01-04' + k, timestamptz '2027-01-04 08:00+00' + k * interval '1 day', timestamptz '2027-01-04 16:00+00' + k * interval '1 day'
			FROM generate_series(1, %d) g CROSS JOIN generate_series(0, 2) k`, associates),
		`ANALYZE work_schedule_assignments`,
		`ANALYZE work_profiles`, `ANALYZE work_profile_qualifications`, `ANALYZE scheduled_shifts`, `ANALYZE coverage`, `ANALYZE work_schedules`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("seed: %v\n%s", err, stmt)
		}
	}
	tap.reset()
	return pool, tap
}

// planOf plans the statement the tap saw last that holds the text, with the arguments it carried.
func (s *proposalTap) planOf(t *testing.T, pool *pgxpool.Pool, text string) (sql, plan string) {
	t.Helper()
	sql, args := s.last(text)
	if sql == "" {
		t.Fatalf("the repository sent no statement with %q", text)
	}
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
	return sql, b.String()
}

var seqScanOn = regexp.MustCompile(`Seq Scan on (\w+)`)

// noSeqScanOn fails for every table of the list that the plan reads whole.
func noSeqScanOn(t *testing.T, what, sql, plan string, tables ...string) {
	t.Helper()
	for _, m := range seqScanOn.FindAllStringSubmatch(plan, -1) {
		for _, table := range tables {
			if m[1] == table {
				t.Errorf("%s reads the whole of %s:\n%s\n%s", what, table, sql, plan)
			}
		}
	}
}

// proposalPlanned is what the plans of the reads of a proposal are asked about: the pool the statements run on, the tracer that
// saw them and the reader that sends them.
type proposalPlanned struct {
	t      *testing.T
	pool   *pgxpool.Pool
	tap    *proposalTap
	reader *postgres.ProposalReader
	big    []string
}

func planDay(s string) shared.LocalDate { d, _ := shared.ParseLocalDate(s); return d }

func (p proposalPlanned) schedules() {
	if got, err := p.reader.SchedulesOverlapping(context.Background(), "WH1", planDay("2027-03-01"), planDay("2027-03-14"), 2); err != nil || len(got) != 2 {
		p.t.Fatalf("%v %v", got, err)
	}
	sql, plan := p.tap.planOf(p.t, p.pool, "FROM work_schedules")
	noSeqScanOn(p.t, "the schedules of a window", sql, plan, p.big...)
}

func (p proposalPlanned) gaps() {
	for _, paths := range [][]shared.QualificationName{nil, {"PICK"}, {"PICK", "PACK", "FORKLIFT"}} {
		got, err := p.reader.OpenGaps(context.Background(), repository.GapQuery{Site: "WH1", From: planDay("2027-02-01"), To: planDay("2027-02-14"), Paths: paths, Limit: proposal.MaxGaps + 1})
		if err != nil || len(got) == 0 {
			p.t.Fatalf("%d gaps, %v", len(got), err)
		}
		sql, plan := p.tap.planOf(p.t, p.pool, "FROM scheduled_shifts s CROSS JOIN LATERAL")
		noSeqScanOn(p.t, fmt.Sprintf("the gaps of a window (paths %v)", paths), sql, plan, p.big...)
		if strings.Contains(plan, "Sort") && !strings.Contains(plan, "Incremental Sort") {
			p.t.Errorf("the gaps are sorted, not read in order (paths %v):\n%s\n%s", paths, sql, plan)
		}
	}
}

func (p proposalPlanned) candidates() {
	for _, paths := range [][]shared.QualificationName{nil, {"PICK"}, {"FORKLIFT"}, {"PICK", "PACK"}} {
		got, err := p.reader.Candidates(context.Background(), repository.CandidateQuery{Site: "WH1", From: planDay("2027-02-01"), To: planDay("2027-02-14"), Paths: paths, Limit: proposal.MaxQualified})
		if err != nil || len(got.Associates) == 0 || len(got.Associates) > proposal.MaxQualified {
			p.t.Fatalf("%d candidates, %v", len(got.Associates), err)
		}
		sql, plan := p.tap.planOf(p.t, p.pool, "FROM work_profiles p WHERE")
		noSeqScanOn(p.t, fmt.Sprintf("the candidates (paths %v)", paths), sql, plan, p.big...)
		// The ids come off the index of the site in order, with no sort, when the paths are common; when they are held by a few
		// the plan starts from the qualifications and sorts those few, finding each profile by its key.
		if strings.Contains(plan, "Sort") && !strings.Contains(plan, "Index Scan using work_profiles_pkey") {
			p.t.Errorf("the candidates are sorted, not read in the order of their ids (paths %v):\n%s\n%s", paths, sql, plan)
		}
		if !strings.Contains(sql, "LIMIT") {
			p.t.Errorf("the candidates are not bounded: %s", sql)
		}
		if _, args := p.tap.last("FROM work_profiles p WHERE"); args[len(args)-1] != proposal.MaxQualified+1 {
			p.t.Errorf("the candidates are read with a limit of %v, want the %d the use case allows, one more to know", args[len(args)-1], proposal.MaxQualified+1)
		}
	}
}

// minutes plans the minutes of the most associates a proposal reads: ONE statement. 135,000 rows are few enough that the planner
// may read them whole for 5,000 ids and that is its choice; what the statement owes is that the index of the assignments by
// associate and day can serve it, which a planner told not to read the table whole shows.
func (p proposalPlanned) minutes() {
	ctx := context.Background()
	ids := make([]shared.AssociateId, repository.MaxMinutesAssociates)
	for i := range ids {
		ids[i] = shared.AssociateId(fmt.Sprintf("A%06d", i*8+1))
	}
	if _, err := p.reader.Minutes(ctx, ids, planDay("2027-02-01"), planDay("2027-02-14")); err != nil {
		p.t.Fatal(err)
	}
	sql, args := p.tap.last("FROM work_schedule_assignments")
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		p.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		p.t.Fatal(err)
	}
	rows, err := tx.Query(ctx, "EXPLAIN "+sql, args...)
	if err != nil {
		p.t.Fatal(err)
	}
	var lines []string
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			p.t.Fatal(err)
		}
		lines = append(lines, l)
	}
	rows.Close()
	if plan := strings.Join(lines, "\n"); !strings.Contains(plan, "work_schedule_assignments_associate_day") {
		p.t.Errorf("the index of the assignments by associate and day cannot serve the minutes:\n%s\n%s", sql, plan)
	}
}

// The reads of a proposal, planned from the statements the repository really sends over 50,000 associates, 5,000 shifts and
// 1,500 schedules: none of the three that carry the volume reads one of the big tables whole, and the order the answer needs
// comes off an index (no sort of the candidates or of the shifts); the minutes are one statement the index of the assignments
// can serve. The read of the facts of the shifts of the gaps by id is not in this claim.
func TestTheReadsOfAProposalAreBoundedByIndexesAt50000AssociatesAnd5000Shifts(t *testing.T) {
	pool, tap := tappedProposalPool(t, 45000, 5000)
	p := proposalPlanned{t: t, pool: pool, tap: tap, reader: postgres.NewProposalReader(pool),
		big: []string{"work_profiles", "work_profile_qualifications", "scheduled_shifts", "coverage", "work_schedules"}}
	p.schedules()
	p.gaps()
	p.candidates()
	p.minutes()
}

// The statements of a proposal, counted by the tracer of the pool: the same number whatever the number of associates of the
// site, so no read is made for each associate. The proposal is the use case over the real repositories.
func TestTheStatementsOfAProposalDoNotGrowWithTheNumberOfAssociates(t *testing.T) {
	counts := map[int]int{}
	var lastTap *proposalTap
	for _, associates := range []int{20, 2000} {
		pool, tap := tappedProposalPool(t, associates, 600)
		svc := proposalServiceOver(pool)
		tap.reset()
		v, err := svc.Propose(context.Background(), proposalWeek())
		if err != nil {
			t.Fatal(err)
		}
		if len(v.Proposed) == 0 {
			t.Fatalf("%d associates: nothing proposed: %+v", associates, v)
		}
		counts[associates], lastTap = tap.count(), tap
	}
	if counts[20] != counts[2000] || counts[20] == 0 {
		t.Fatalf("statements of a proposal with 20 associates: %d, with 2000: %d", counts[20], counts[2000])
	}
	t.Logf("a proposal is %d statements, whatever the number of associates", counts[20])
	for _, sql := range lastTap.statements() {
		t.Log(strings.Join(strings.Fields(sql), " "))
	}
}

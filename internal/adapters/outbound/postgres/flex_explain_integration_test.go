//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// sqlTap is a pgx tracer that remembers the last statement and arguments the pool sent, so a test can plan the statement the
// repository really sends and not one written beside it.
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

// find returns the last statement that holds the text, with its arguments.
func (s *sqlTap) find(text string) (string, []any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.sqls) - 1; i >= 0; i-- {
		if strings.Contains(s.sqls[i], text) {
			return s.sqls[i], s.args[i]
		}
	}
	return "", nil
}

// tappedPool is a pool over a migrated database holding 50,000 skewed offers: 90% at WH1, 80% VET, 6 paths over 2000 shifts, and
// 7 in 1000 of them still OPEN (on distinct keys, the unique index of the open offers refuses any other).
func tappedPool(t *testing.T) (*pgxpool.Pool, *sqlTap) {
	t.Helper()
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	tap := &sqlTap{}
	cfg.ConnConfig.Tracer = tap
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO flex_offers (id, site, scheduled_shift_id, path_id, kind, heads_offered, heads_accepted, opens_at, closes_at, reason_code, state, close_reason, version, opened_at, closed_at, updated_at)
		SELECT gen_random_uuid(), CASE WHEN g % 10 < 9 THEN 'WH1' WHEN g % 20 = 9 THEN 'WH2' ELSE 'WH3' END,
		       ('0194f3c2-7b1a-7c3e-8a5d-' || lpad(to_hex(g % 2000), 12, '0'))::uuid, 'P' || (g % 6), CASE WHEN g % 5 = 0 THEN 'VTO' ELSE 'VET' END, 2, 0,
		       timestamptz '2027-01-01', timestamptz '2027-01-02', CASE WHEN g % 5 = 0 THEN 'OVERSTAFFED' ELSE 'UNDERSTAFFED' END,
		       CASE WHEN o THEN 'OPEN' ELSE 'CLOSED' END, CASE WHEN o THEN NULL ELSE 'WITHDRAWN' END, CASE WHEN o THEN 1 ELSE 2 END,
		       timestamptz '2026-12-01', CASE WHEN o THEN NULL ELSE timestamptz '2026-12-02' END, CASE WHEN o THEN timestamptz '2026-12-01' ELSE timestamptz '2026-12-02' END
		FROM (SELECT g, (g > 49000 AND g % 7 = 0) AS o FROM generate_series(1, 50000) g) s`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ANALYZE flex_offers`); err != nil {
		t.Fatal(err)
	}
	return pool, tap
}

// flexPlanOf plans the statement the tap saw last that holds the text, with the arguments it carried.
func flexPlanOf(t *testing.T, pool *pgxpool.Pool, tap *sqlTap, text string) (sql, plan string) {
	t.Helper()
	sql, args := tap.find(text)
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

// Every listing the repository can send, planned from the statement it really sends over 50,000 offers: for each of the 32
// combinations of the five filters, with and without the keyset cursor, the plan reads an index and sorts nothing (an index
// delivers the order the page needs, so a page costs the page and not the offers that match), except that a listing of one shift
// may sort that shift's own offers.
func TestEveryFlexListingIsServedInOrderByAnIndexAt50000Offers(t *testing.T) {
	pool, tap := tappedPool(t)
	repo := postgres.NewFlexOfferRepo(pool)
	cursor := &repository.FlexCursor{Site: "WH1", Shift: explainShift, Path: "P1", Id: flex.Id("0194f3c2-7b1a-7c3e-8a5f-000000000000")}
	for mask := 0; mask < 32; mask++ {
		for _, after := range []*repository.FlexCursor{nil, cursor} {
			f := filterOf(mask, after)
			if _, err := repo.List(context.Background(), f); err != nil {
				t.Fatal(err)
			}
			sql, plan := flexPlanOf(t, pool, tap, "FROM flex_offers")
			if !listingPlanIsGood(f, plan) {
				t.Errorf("filter %+v cursor %v:\n%s\n%s", f, after != nil, sql, plan)
			}
		}
	}
}

const explainShift = shared.ScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-000000000010")

// filterOf is the filter that sets the fields named by the bits of the mask: site, shift, path, kind and state.
func filterOf(mask int, after *repository.FlexCursor) repository.FlexFilter {
	f := repository.FlexFilter{Limit: 100, After: after}
	if mask&1 != 0 {
		f.Site = "WH1"
	}
	if mask&2 != 0 {
		f.Shift = explainShift
	}
	if mask&4 != 0 {
		f.Path = "P1"
	}
	if mask&8 != 0 {
		f.Kind = flex.KindVET
	}
	if mask&16 != 0 {
		f.State = flex.StateOpen
	}
	return f
}

// listingPlanIsGood holds a plan to the rule: nothing reads the whole table, and nothing sorts but the offers of one shift (the
// planner prefers a sort of a few rows, each shift holds a handful, to a walk of the index over scattered pages).
func listingPlanIsGood(f repository.FlexFilter, plan string) bool {
	if strings.Contains(plan, "Seq Scan") {
		return false
	}
	if !strings.Contains(plan, "Sort") {
		return true
	}
	return f.Shift != "" && (strings.Contains(plan, "Index Cond: (scheduled_shift_id =") || strings.Contains(plan, "Index Cond: ((scheduled_shift_id ="))
}

// The statements that lock open offers read the partial unique index and nothing else, and name the order of their locks with
// columns of the table, so the order is the one of the keys and not the one of the text the select list turns them into.
func TestTheStatementsThatLockOpenFlexOffersReadTheIndexOfTheOpenOnesInTheOrderOfTheirKeys(t *testing.T) {
	pool, tap := tappedPool(t)
	repo := postgres.NewFlexOfferRepo(pool)
	uow := postgres.NewUnitOfWork(pool)
	const shift = explainShift
	for name, call := range map[string]func(context.Context) error{
		"the keys": func(ctx context.Context) error {
			_, err := repo.LockOpen(ctx, []flex.Key{{Shift: shift, Path: "P1"}, {Shift: shift, Path: "P2"}})
			return err
		},
		"the shift": func(ctx context.Context) error { _, err := repo.LockOpenOfShift(ctx, shift); return err },
	} {
		if err := uow.Do(context.Background(), call); err != nil {
			t.Fatal(name, err)
		}
		sql, plan := flexPlanOf(t, pool, tap, "FOR UPDATE")
		if strings.Contains(plan, "Seq Scan") {
			t.Errorf("%s reads the whole table:\n%s\n%s", name, sql, plan)
		}
		if !strings.Contains(sql, `ORDER BY flex_offers.scheduled_shift_id, flex_offers.path_id COLLATE "C", flex_offers.id FOR UPDATE`) {
			t.Errorf("%s does not order its locks by the columns of the table: %s", name, sql)
		}
	}
}

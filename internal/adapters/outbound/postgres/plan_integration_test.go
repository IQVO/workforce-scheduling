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
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// queryRecorder is a pgx tracer that keeps the SQL and the arguments of the last listing the
// repository sent, so the plan of the real statement can be read back.
type queryRecorder struct {
	mu   sync.Mutex
	sql  string
	args []any
}

func (r *queryRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "FROM scheduled_shifts") && strings.Contains(data.SQL, "ORDER BY") {
		r.mu.Lock()
		r.sql, r.args = data.SQL, append([]any(nil), data.Args...)
		r.mu.Unlock()
	}
	return ctx
}

func (r *queryRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (r *queryRecorder) last() (string, []any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sql, r.args
}

// populate stores n shifts: half on site WH1, half on WH2, over 100 consecutive dates.
func populate(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO scheduled_shifts (id, site, shift_date, code, start_at, end_at, start_offset_seconds, end_offset_seconds, status, pattern_version, version)
		SELECT ('0194f3c2-7b1a-7c3e-8a5d-' || lpad(to_hex(n), 12, '0'))::uuid, CASE WHEN n % 2 = 0 THEN 'WH1' ELSE 'WH2' END, DATE '2026-01-01' + (n / 2 % 100), 'S' || (n / 200),
			TIMESTAMPTZ '2026-01-01 00:00:00+00' + (n / 2 % 100) * INTERVAL '1 day' + INTERVAL '6 hours',
			TIMESTAMPTZ '2026-01-01 00:00:00+00' + (n / 2 % 100) * INTERVAL '1 day' + INTERVAL '14 hours', 0, 0, 'SCHEDULED', 1, 1
		FROM generate_series(0, $1 - 1) AS n`, n)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `ANALYZE scheduled_shifts`); err != nil {
		t.Fatal(err)
	}
}

func date(t *testing.T, s string) shared.LocalDate {
	t.Helper()
	d, err := shared.ParseLocalDate(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// The listing is served by an index: with 5000 rows, filtered by site, no plan reads the whole
// table; when the filter is the site and the dates (the calendar views), the plan reads the keyset
// index in the sort order and sorts nothing.
func TestTheListingUsesTheKeysetIndex(t *testing.T) {
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(pgtest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	rec := &queryRecorder{}
	cfg.ConnConfig.Tracer = rec
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	populate(t, pool, 5000)
	if got := pgtest.Count(t, pool, "scheduled_shifts"); got != 5000 {
		t.Fatalf("%d rows, want 5000", got)
	}
	repo := postgres.NewShiftRepo(pool)
	days := repository.ShiftFilter{Site: "WH1", From: date(t, "2026-02-01"), To: date(t, "2026-02-03"), Limit: 20}
	first, err := repo.List(ctx, days)
	if err != nil || len(first) != 20 {
		t.Fatalf("first page: %d rows, %v", len(first), err)
	}
	last := first[len(first)-1]
	next := &repository.ShiftAfter{Date: last.Date(), Start: last.Window().Start, Id: last.Id()}
	paged := days
	paged.After = next
	cases := []struct {
		name    string
		f       repository.ShiftFilter
		ordered bool // the keyset index delivers the order: no Sort node
	}{
		{"site and dates", days, true},
		{"site, dates and a cursor", paged, true},
		{"site, a code and a cursor", repository.ShiftFilter{Site: "WH1", Code: "S3", Limit: 20, After: next}, false},
	}
	for _, c := range cases {
		if _, err := repo.List(ctx, c.f); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		sql, args := rec.last()
		text := explain(ctx, t, pool, sql, args)
		if strings.Contains(text, "Seq Scan on scheduled_shifts") {
			t.Fatalf("%s: the plan reads the whole table:\n%s\nfor %s", c.name, text, sql)
		}
		if c.ordered && (!strings.Contains(text, "Index Scan using scheduled_shifts_keyset") || strings.Contains(text, "Sort")) {
			t.Fatalf("%s: the plan does not read the keyset index in order:\n%s\nfor %s", c.name, text, sql)
		}
	}
}

func explain(ctx context.Context, t *testing.T, pool *pgxpool.Pool, sql string, args []any) string {
	t.Helper()
	rows, err := pool.Query(ctx, "EXPLAIN "+sql, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return plan.String()
}

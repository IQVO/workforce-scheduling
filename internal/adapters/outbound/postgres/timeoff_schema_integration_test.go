//go:build integration

package postgres_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// Migration 0010 on its own: one step down removes the table and its indexes and leaves every earlier table alone, and one
// step up brings it back with the partial index of the approved windows.
func TestMigration0010StepsDownAndUpWithoutTouchingTheRest(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	m, err := postgres.Migrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	// changed because: migration 0011 sits on top of 0010, so the test first goes to version 10.
	if err := m.Migrate(10); err != nil {
		t.Fatalf("down to 10: %v", err)
	}
	conn, ctx := connect(t, dsn)
	if err := m.Steps(-1); err != nil {
		t.Fatalf("one step down: %v", err)
	}
	if tableExists(ctx, t, conn, "time_off_requests") {
		t.Fatal("time_off_requests survived its down migration")
	}
	for _, table := range []string{"work_schedules", "work_schedule_assignments", "schedule_adherence", "coverage", "outbox_events"} {
		if !tableExists(ctx, t, conn, table) {
			t.Fatalf("%s was dropped by the down migration of 0010", table)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("one step up: %v", err)
	}
	var pred string
	if err := conn.QueryRow(ctx, `SELECT pg_get_expr(i.indpred, i.indrelid) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = 'time_off_requests_approved_window'`).Scan(&pred); err != nil || !strings.Contains(pred, "APPROVED") {
		t.Fatalf("the index of the approved windows is missing or not partial: %q %v", pred, err)
	}
}

// Every CHECK of the table refuses the first row the code never writes, named by the constraint that did.
func TestEveryTimeOffCheckRefusesItsFirstBadRow(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	conn, ctx := connect(t, dsn)
	const start, end, req = "2026-12-28 00:00+00", "2026-12-29 00:00+00", "2026-12-20 12:00+00"
	row := func(over map[string]string) error {
		cols := map[string]string{
			"site": "'WH1'", "associate_id": "'A1'", "window_start": "'" + start + "'", "window_end": "'" + end + "'", "reason_code": "'FAMILY'", "state": "'REQUESTED'",
			"version": "1", "requested_at": "'" + req + "'", "approved_at": "NULL", "declined_at": "NULL", "cancelled_at": "NULL", "updated_at": "'" + req + "'",
		}
		for k, v := range over {
			cols[k] = v
		}
		names, values := []string{"id"}, []string{"gen_random_uuid()"}
		for k, v := range cols {
			names, values = append(names, k), append(values, v)
		}
		_, err := conn.Exec(ctx, fmt.Sprintf("INSERT INTO time_off_requests (%s) VALUES (%s)", strings.Join(names, ","), strings.Join(values, ",")))
		return err
	}
	const later, latest = "'2026-12-21 09:00+00'", "'2026-12-22 09:00+00'"
	for name, tc := range map[string]struct {
		over       map[string]string
		constraint string // "" the row is stored
	}{
		"a request":                                   {nil, ""},
		"an approved request":                         {map[string]string{"state": "'APPROVED'", "version": "2", "approved_at": later, "updated_at": later}, ""},
		"a declined request":                          {map[string]string{"state": "'DECLINED'", "version": "2", "declined_at": later, "updated_at": later}, ""},
		"a cancelled request":                         {map[string]string{"state": "'CANCELLED'", "version": "2", "cancelled_at": later, "updated_at": later}, ""},
		"a cancelled approval":                        {map[string]string{"state": "'CANCELLED'", "version": "3", "approved_at": later, "cancelled_at": latest, "updated_at": latest}, ""},
		"a window of 366 days and 1h":                 {map[string]string{"window_end": "'2027-12-29 01:00+00'"}, ""},
		"an empty window":                             {map[string]string{"window_end": "'" + start + "'"}, "time_off_requests_window_check"},
		"a backwards window":                          {map[string]string{"window_end": "'2026-12-27 00:00+00'"}, "time_off_requests_window_check"},
		"a window with seconds":                       {map[string]string{"window_end": "'2026-12-29 00:00:30+00'"}, "time_off_requests_minutes_check"},
		"a window that is too long":                   {map[string]string{"window_end": "'2027-12-29 01:01+00'"}, "time_off_requests_length_check"},
		"a window before 2000":                        {map[string]string{"window_start": "'1999-12-31 00:00+00'", "window_end": "'1999-12-31 08:00+00'"}, "time_off_requests_years_check"},
		"a window after 2100":                         {map[string]string{"window_start": "'2100-12-31 20:00+00'", "window_end": "'2101-01-01 00:00+00'"}, "time_off_requests_years_check"},
		"a reason that is free text":                  {map[string]string{"reason_code": "'flu'"}, "time_off_requests_reason_check"},
		"a reason that is a health one":               {map[string]string{"reason_code": "'SICK'"}, "time_off_requests_reason_check"},
		"a state that is not one":                     {map[string]string{"state": "'PENDING'"}, "time_off_requests_state_check"},
		"a site of 65 bytes":                          {map[string]string{"site": "'" + strings.Repeat("s", 65) + "'"}, "time_off_requests_site_check"},
		"an empty associate":                          {map[string]string{"associate_id": "''"}, "time_off_requests_associate_check"},
		"an infinite request stamp":                   {map[string]string{"requested_at": "'infinity'", "updated_at": "'infinity'"}, "time_off_requests_instants_check"},
		"an approval stamp on a request":              {map[string]string{"approved_at": later, "version": "2", "updated_at": later}, "time_off_requests_approved_at_check"},
		"an approved request without its stamp":       {map[string]string{"state": "'APPROVED'", "version": "1"}, "time_off_requests_approved_at_check"},
		"a decline stamp on a request":                {map[string]string{"declined_at": later, "version": "2", "updated_at": later}, "time_off_requests_declined_at_check"},
		"a declined request without its stamp":        {map[string]string{"state": "'DECLINED'", "version": "1"}, "time_off_requests_declined_at_check"},
		"a cancellation stamp on a request":           {map[string]string{"cancelled_at": later, "version": "2", "updated_at": later}, "time_off_requests_cancelled_at_check"},
		"a cancelled request without its stamp":       {map[string]string{"state": "'CANCELLED'", "version": "1"}, "time_off_requests_cancelled_at_check"},
		"a declined request with an approval":         {map[string]string{"state": "'DECLINED'", "version": "3", "approved_at": later, "declined_at": latest, "updated_at": latest}, "time_off_requests_approved_at_check"},
		"a version that counts no decision":           {map[string]string{"state": "'APPROVED'", "version": "1", "approved_at": later, "updated_at": later}, "time_off_requests_version_check"},
		"a version ahead of the decisions":            {map[string]string{"version": "2"}, "time_off_requests_version_check"},
		"an approval before the request":              {map[string]string{"state": "'APPROVED'", "version": "2", "approved_at": "'2026-12-19 00:00+00'", "updated_at": "'2026-12-19 00:00+00'"}, "time_off_requests_order_check"},
		"a cancellation before the approval":          {map[string]string{"state": "'CANCELLED'", "version": "3", "approved_at": latest, "cancelled_at": later, "updated_at": latest}, "time_off_requests_order_check"},
		"an update time that is not the latest stamp": {map[string]string{"state": "'APPROVED'", "version": "2", "approved_at": later, "updated_at": latest}, "time_off_requests_order_check"},
	} {
		err := row(tc.over)
		pg, ok := err.(*pgconn.PgError)
		switch {
		case tc.constraint == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.constraint != "" && (!ok || pg.ConstraintName != tc.constraint):
			t.Errorf("%s: error = %v, want the constraint %s", name, err, tc.constraint)
		}
	}
}

// The reads that the roster and the listing do over 50000 requests are served by the indexes: no sequential scan of the table
// in the plan of the approved windows of associates, of the listing of a site, of an associate, of a state and of a span, and
// of the keyset page after a cursor.
func TestTimeOffReadsAreIndexedAt50000Requests(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	conn, ctx := connect(t, dsn)
	if _, err := conn.Exec(ctx, `INSERT INTO time_off_requests (id, site, associate_id, window_start, window_end, reason_code, state, version, requested_at, approved_at, updated_at)
		SELECT gen_random_uuid(), 'WH' || (g % 5), 'A' || (g % 5000), x.ts, x.ts + interval '1 day', 'FAMILY',
		       CASE WHEN g % 3 = 0 THEN 'APPROVED' ELSE 'REQUESTED' END, CASE WHEN g % 3 = 0 THEN 2 ELSE 1 END, timestamptz '2026-01-01',
		       CASE WHEN g % 3 = 0 THEN timestamptz '2026-01-02' END, CASE WHEN g % 3 = 0 THEN timestamptz '2026-01-02' ELSE timestamptz '2026-01-01' END
		FROM generate_series(1, 50000) AS g, LATERAL (SELECT timestamptz '2027-01-01' + (g % 700) * interval '1 day' AS ts) AS x`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `ANALYZE time_off_requests`); err != nil {
		t.Fatal(err)
	}
	cols := `SELECT id FROM time_off_requests`
	order := ` ORDER BY site COLLATE "C", associate_id COLLATE "C", id LIMIT 100`
	span := `tstzrange(window_start, window_end, '[)') && tstzrange(timestamptz '2027-03-01', timestamptz '2027-03-03', '[)')`
	for name, sql := range map[string]string{
		"the approved windows of associates": `SELECT t.window_start FROM unnest(ARRAY['A1', 'A2', 'A3']) AS a(id) JOIN time_off_requests t ON t.associate_id = a.id AND t.state = 'APPROVED'
			AND tstzrange(t.window_start, t.window_end, '[)') && tstzrange(timestamptz '2027-03-01', timestamptz '2027-03-03', '[)')`,
		"the listing of a site":            cols + ` WHERE site = 'WH1'` + order,
		"the listing of an associate":      cols + ` WHERE associate_id = 'A17'` + order,
		"the listing of a state":           cols + ` WHERE state = 'APPROVED'` + order,
		"the listing of a span":            cols + ` WHERE ` + span + order,
		"the listing of a site and a span": cols + ` WHERE site = 'WH1' AND ` + span + order,
		"the page after a cursor":          cols + ` WHERE (site COLLATE "C", associate_id COLLATE "C", id) > ('WH2', 'A17', '0194f3c2-7b1a-7c3e-8a5e-000000000001'::uuid)` + order,
		"the listing of everything":        cols + order,
		"the load of one request":          `SELECT id FROM time_off_requests WHERE id = '0194f3c2-7b1a-7c3e-8a5e-000000000001'`,
	} {
		var plan []byte
		if err := conn.QueryRow(ctx, `EXPLAIN (FORMAT JSON) `+sql).Scan(&plan); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var doc []struct {
			Plan map[string]any `json:"Plan"`
		}
		if err := json.Unmarshal(plan, &doc); err != nil || len(doc) != 1 {
			t.Fatalf("%s: plan %s: %v", name, plan, err)
		}
		if scan := seqScanOf(doc[0].Plan, "time_off_requests"); scan {
			t.Errorf("%s reads the table sequentially:\n%s", name, plan)
		}
	}
}

// seqScanOf reports whether the plan holds a sequential scan of the relation.
func seqScanOf(node map[string]any, relation string) bool {
	if node["Node Type"] == "Seq Scan" && node["Relation Name"] == relation {
		return true
	}
	children, _ := node["Plans"].([]any)
	for _, c := range children {
		if child, ok := c.(map[string]any); ok && seqScanOf(child, relation) {
			return true
		}
	}
	return false
}

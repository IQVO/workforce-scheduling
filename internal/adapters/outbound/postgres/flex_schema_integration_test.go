//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// Migration 0011 on its own: one step down removes both tables and their indexes and leaves every earlier table alone, and one
// step up brings them back with the partial index that keeps one open offer per shift and path.
func TestMigration0011StepsDownAndUpWithoutTouchingTheRest(t *testing.T) {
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
	if err := m.Steps(-1); err != nil {
		t.Fatalf("one step down: %v", err)
	}
	for _, table := range []string{"flex_offers", "flex_offer_acceptances"} {
		if tableExists(ctx, t, conn, table) {
			t.Fatalf("%s survived its down migration", table)
		}
	}
	for _, table := range []string{"work_schedules", "work_schedule_assignments", "schedule_adherence", "coverage", "time_off_requests", "outbox_events"} {
		if !tableExists(ctx, t, conn, table) {
			t.Fatalf("%s was dropped by the down migration of 0011", table)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("one step up: %v", err)
	}
	var pred string
	if err := conn.QueryRow(ctx, `SELECT pg_get_expr(i.indpred, i.indrelid) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = 'flex_offers_one_open_per_key' AND i.indisunique`).Scan(&pred); err != nil || !strings.Contains(pred, "OPEN") {
		t.Fatalf("the unique index of the open offers is missing or not partial: %q %v", pred, err)
	}
}

// flexRow is the columns of a stored offer: the defaults are a VET of 3 heads over a window of a day that is OPEN at version 1.
func flexRow(over map[string]string) map[string]string {
	cols := map[string]string{
		"id": "gen_random_uuid()", "site": "'WH1'", "scheduled_shift_id": "'0194f3c2-7b1a-7c3e-8a5d-000000000001'", "path_id": "'PICK'", "kind": "'VET'",
		"heads_offered": "3", "heads_accepted": "0", "opens_at": "'2026-12-26 09:00+00'", "closes_at": "'2026-12-27 09:00+00'", "reason_code": "'UNDERSTAFFED'",
		"state": "'OPEN'", "close_reason": "NULL", "version": "1", "opened_at": "'2026-12-26 09:00+00'", "closed_at": "NULL", "updated_at": "'2026-12-26 09:00+00'",
	}
	for k, v := range over {
		cols[k] = v
	}
	return cols
}

// Every CHECK of the table refuses the first row the code never writes, named by the constraint that did, and the rows the code
// does write are stored.
func TestEveryFlexOfferCheckRefusesItsFirstBadRow(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	conn, ctx := connect(t, dsn)
	n := 0
	insert := func(over map[string]string) error {
		n++
		// every row is on a shift of its own so the one open offer per key never answers for another constraint
		over2 := map[string]string{"scheduled_shift_id": fmt.Sprintf("'0194f3c2-7b1a-7c3e-8a5d-%012x'", n)}
		for k, v := range over {
			over2[k] = v
		}
		var names, values []string
		for k, v := range flexRow(over2) {
			names, values = append(names, k), append(values, v)
		}
		_, err := conn.Exec(ctx, fmt.Sprintf("INSERT INTO flex_offers (%s) VALUES (%s)", strings.Join(names, ","), strings.Join(values, ",")))
		return err
	}
	const later, latest = "'2026-12-26 10:00+00'", "'2026-12-26 11:00+00'"
	filled := map[string]string{"state": "'FILLED'", "close_reason": "'FILLED'", "heads_accepted": "3", "version": "5", "closed_at": latest, "updated_at": latest}
	closed := func(reason string, kind string) map[string]string {
		m := map[string]string{"state": "'CLOSED'", "close_reason": "'" + reason + "'", "heads_accepted": "1", "version": "3", "closed_at": latest, "updated_at": latest}
		if kind == "VTO" {
			m["kind"], m["reason_code"] = "'VTO'", "'OVERSTAFFED'"
		}
		return m
	}
	with := func(base map[string]string, over map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range base {
			out[k] = v
		}
		for k, v := range over {
			out[k] = v
		}
		return out
	}
	for name, tc := range map[string]struct {
		over       map[string]string
		constraint string // "" the row is stored
	}{
		"an open VET":                                {nil, ""},
		"an open VTO":                                {map[string]string{"kind": "'VTO'", "reason_code": "'LOW_VOLUME'"}, ""},
		"an open offer with a head taken":            {map[string]string{"heads_accepted": "1", "version": "2", "updated_at": later}, ""},
		"a filled offer":                             {filled, ""},
		"a VET closed by the gap":                    {closed("GAP_CLOSED", "VET"), ""},
		"a VTO closed by the surplus":                {closed("SURPLUS_GONE", "VTO"), ""},
		"a VET withdrawn":                            {closed("WITHDRAWN", "VET"), ""},
		"a VTO whose window ended":                   {closed("WINDOW_ENDED", "VTO"), ""},
		"a shift cancelled under a VET":              {closed("SHIFT_CANCELLED", "VET"), ""},
		"a window of 14 days":                        {map[string]string{"closes_at": "'2027-01-09 09:00+00'"}, ""},
		"a site of 65 bytes":                         {map[string]string{"site": "'" + strings.Repeat("s", 65) + "'"}, "flex_offers_site_check"},
		"an empty path":                              {map[string]string{"path_id": "''"}, "flex_offers_path_check"},
		"a kind that is not one":                     {map[string]string{"kind": "'vet'"}, "flex_offers_kind_check"},
		"no heads":                                   {map[string]string{"heads_offered": "0"}, "flex_offers_end_check"},
		"101 heads":                                  {map[string]string{"heads_offered": "101"}, "flex_offers_heads_check"},
		"more heads taken than offered":              {map[string]string{"heads_accepted": "4", "version": "5"}, "flex_offers_end_check"}, // the end check names it first: PostgreSQL tries the CHECKs by name
		"an empty window":                            {map[string]string{"closes_at": "'2026-12-26 09:00+00'"}, "flex_offers_window_check"},
		"a backwards window":                         {map[string]string{"closes_at": "'2026-12-26 08:00+00'"}, "flex_offers_window_check"},
		"a window with seconds":                      {map[string]string{"closes_at": "'2026-12-27 09:00:30+00'"}, "flex_offers_minutes_check"},
		"a window of 14 days and a minute":           {map[string]string{"closes_at": "'2027-01-09 09:01+00'"}, "flex_offers_length_check"},
		"a window before 2000":                       {map[string]string{"opens_at": "'1999-12-31 00:00+00'", "closes_at": "'1999-12-31 08:00+00'"}, "flex_offers_years_check"},
		"a window after 2100":                        {map[string]string{"opens_at": "'2100-12-31 20:00+00'", "closes_at": "'2101-01-01 00:00+00'"}, "flex_offers_years_check"},
		"a VET reason on a VTO":                      {map[string]string{"kind": "'VTO'", "reason_code": "'UNDERSTAFFED'"}, "flex_offers_reason_check"},
		"a VTO reason on a VET":                      {map[string]string{"reason_code": "'LOW_VOLUME'"}, "flex_offers_reason_check"},
		"a reason that is free text":                 {map[string]string{"reason_code": "'they are all sick'"}, "flex_offers_reason_check"},
		"a state that is not one":                    {map[string]string{"state": "'DONE'"}, "flex_offers_end_check"},
		"an open offer with a close reason":          {map[string]string{"close_reason": "'WITHDRAWN'"}, "flex_offers_end_check"},
		"an open offer with a close stamp":           {map[string]string{"closed_at": latest, "updated_at": latest}, "flex_offers_end_check"},
		"an open offer with every head taken":        {map[string]string{"heads_accepted": "3", "version": "4", "updated_at": later}, "flex_offers_end_check"},
		"a filled offer that says another":           {with(filled, map[string]string{"close_reason": "'WITHDRAWN'"}), "flex_offers_end_check"},
		"a filled offer with a head free":            {with(filled, map[string]string{"heads_accepted": "2", "version": "4"}), "flex_offers_end_check"},
		"a closed offer with every head taken":       {with(closed("WITHDRAWN", "VET"), map[string]string{"heads_accepted": "3", "version": "5"}), "flex_offers_end_check"},
		"a closed offer with no stamp":               {with(closed("WITHDRAWN", "VET"), map[string]string{"closed_at": "NULL"}), "flex_offers_end_check"},
		"a VET closed by a surplus gone":             {closed("SURPLUS_GONE", "VET"), "flex_offers_end_check"},
		"a VTO closed by a gap":                      {closed("GAP_CLOSED", "VTO"), "flex_offers_end_check"},
		"a closed offer that says FILLED":            {closed("FILLED", "VET"), "flex_offers_end_check"},
		"a closed offer with a reason of no one":     {closed("BORED", "VET"), "flex_offers_end_check"},
		"an infinite stamp":                          {map[string]string{"opened_at": "'infinity'", "updated_at": "'infinity'"}, "flex_offers_instants_check"},
		"a version that counts no head":              {map[string]string{"heads_accepted": "1"}, "flex_offers_version_check"},
		"a version ahead of the heads":               {map[string]string{"version": "2"}, "flex_offers_version_check"},
		"a filled offer one version short":           {with(filled, map[string]string{"version": "4"}), "flex_offers_version_check"},
		"an update before the opening":               {map[string]string{"updated_at": "'2026-12-26 08:00+00'"}, "flex_offers_order_check"},
		"a close stamp that is not the last":         {with(closed("WITHDRAWN", "VET"), map[string]string{"updated_at": "'2026-12-26 12:00+00'"}), "flex_offers_order_check"},
		"a head taken at the instant of the opening": {map[string]string{"heads_accepted": "1", "version": "2"}, ""},
	} {
		err := insert(tc.over)
		pg, ok := err.(*pgconn.PgError)
		switch {
		case tc.constraint == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.constraint != "" && (!ok || pg.ConstraintName != tc.constraint):
			t.Errorf("%s: error = %v, want the constraint %s", name, err, tc.constraint)
		}
	}
}

// The unique index of the open offers refuses a second OPEN offer of one shift and path, and no other: a closed one, another path
// and another shift sit beside it. The heads are unique per offer and per position.
func TestOneOpenFlexOfferPerShiftAndPathAndOneHeadPerAssociate(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	conn, ctx := connect(t, dsn)
	put := func(over map[string]string) error {
		var names, values []string
		for k, v := range flexRow(over) {
			names, values = append(names, k), append(values, v)
		}
		_, err := conn.Exec(ctx, fmt.Sprintf("INSERT INTO flex_offers (%s) VALUES (%s)", strings.Join(names, ","), strings.Join(values, ",")))
		return err
	}
	constraintOf := func(err error) string {
		if pg, ok := err.(*pgconn.PgError); ok {
			return pg.ConstraintName
		}
		return fmt.Sprint(err)
	}
	if err := put(map[string]string{"id": "'0194f3c2-7b1a-7c3e-8a5f-000000000001'"}); err != nil {
		t.Fatal(err)
	}
	if err := put(nil); constraintOf(err) != "flex_offers_one_open_per_key" {
		t.Fatalf("a second open offer of the key = %v", err)
	}
	for name, over := range map[string]map[string]string{
		"another path":              {"path_id": "'PACK'"},
		"another shift":             {"scheduled_shift_id": "'0194f3c2-7b1a-7c3e-8a5d-000000000002'"},
		"a closed offer of the key": {"state": "'CLOSED'", "close_reason": "'WITHDRAWN'", "closed_at": "'2026-12-26 10:00+00'", "updated_at": "'2026-12-26 10:00+00'", "version": "2"},
	} {
		if err := put(over); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	assertHeadConstraints(t, ctx, conn, constraintOf)
}

// assertHeadConstraints holds the table of the heads to its keys and checks: one head for each associate, one for each position, a
// position of 1 to 100, and the heads go with the offer.
func assertHeadConstraints(t *testing.T, ctx context.Context, conn *pgx.Conn, constraintOf func(error) string) {
	t.Helper()
	const offer = "'0194f3c2-7b1a-7c3e-8a5f-000000000001'"
	ins := func(who string, pos int) error {
		_, err := conn.Exec(ctx, fmt.Sprintf(`INSERT INTO flex_offer_acceptances (flex_offer_id, associate_id, accepted_at, position) VALUES (%s, %s, '2026-12-26 10:00+00', %d)`, offer, who, pos))
		return err
	}
	if err := ins("'A1'", 1); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, who  string
		pos        int
		constraint string
	}{
		{"the same associate twice", "'A1'", 2, "flex_offer_acceptances_pkey"},
		{"the same position twice", "'A2'", 1, "flex_offer_acceptances_position_key"},
		{"an empty associate", "''", 2, "flex_offer_acceptances_associate_check"},
		{"position 0", "'A2'", 0, "flex_offer_acceptances_position_check"},
		{"position 101", "'A2'", 101, "flex_offer_acceptances_position_check"},
		{"another associate, next one", "'A2'", 2, ""},
	} {
		if err := ins(tc.who, tc.pos); (tc.constraint == "") != (err == nil) || (err != nil && constraintOf(err) != tc.constraint) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.constraint)
		}
	}
	if _, err := conn.Exec(ctx, `INSERT INTO flex_offer_acceptances (flex_offer_id, associate_id, accepted_at, position) VALUES ('0194f3c2-7b1a-7c3e-8a5f-00000000ffff', 'A1', now(), 1)`); err == nil {
		t.Fatal("a head of an offer that is not there was stored")
	}
	if _, err := conn.Exec(ctx, `DELETE FROM flex_offers WHERE id = `+offer); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM flex_offer_acceptances`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("heads left after the offer went: %d %v", left, err)
	}
}

// The reads of the closer and of the listing are served by the indexes at 50000 offers: no sequential scan in the plan of the open
// offers of a key, of the open offers of a shift, of a listing by site, by shift, by path, by kind and by state, and of the keyset
// page after a cursor.
func TestFlexOfferReadsAreIndexedAt50000Offers(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	conn, ctx := connect(t, dsn)
	if _, err := conn.Exec(ctx, `INSERT INTO flex_offers (id, site, scheduled_shift_id, path_id, kind, heads_offered, heads_accepted, opens_at, closes_at, reason_code, state, close_reason, version, opened_at, closed_at, updated_at)
		SELECT gen_random_uuid(), 'WH' || (g % 5), ('0194f3c2-7b1a-7c3e-8a5d-' || lpad(to_hex(g / 3), 12, '0'))::uuid, 'P' || (g % 3), 'VET', 2, 0,
		       timestamptz '2027-01-01', timestamptz '2027-01-02', 'UNDERSTAFFED',
		       CASE WHEN g % 10 = 0 THEN 'OPEN' ELSE 'CLOSED' END, CASE WHEN g % 10 = 0 THEN NULL ELSE 'WITHDRAWN' END,
		       CASE WHEN g % 10 = 0 THEN 1 ELSE 2 END, timestamptz '2026-12-01', CASE WHEN g % 10 = 0 THEN NULL ELSE timestamptz '2026-12-02' END,
		       CASE WHEN g % 10 = 0 THEN timestamptz '2026-12-01' ELSE timestamptz '2026-12-02' END
		FROM generate_series(1, 50000) AS g`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `ANALYZE flex_offers`); err != nil {
		t.Fatal(err)
	}
	const shift = "0194f3c2-7b1a-7c3e-8a5d-000000000010"
	for name, q := range map[string]string{
		"the open offers of keys":    `SELECT id FROM flex_offers WHERE state = 'OPEN' AND (scheduled_shift_id, path_id) IN (SELECT t.s::uuid, t.p FROM unnest(ARRAY['` + shift + `','` + shift + `'], ARRAY['P0','P1']) AS t(s, p)) ORDER BY scheduled_shift_id, path_id COLLATE "C", id FOR UPDATE`,
		"the open offers of a shift": `SELECT id FROM flex_offers WHERE state = 'OPEN' AND scheduled_shift_id = '` + shift + `' ORDER BY scheduled_shift_id, path_id COLLATE "C", id FOR UPDATE`,
		"the listing by site":        `SELECT id FROM flex_offers WHERE site = 'WH1' ORDER BY site COLLATE "C", scheduled_shift_id, path_id COLLATE "C", id LIMIT 100`,
		"the listing by shift":       `SELECT id FROM flex_offers WHERE scheduled_shift_id = '` + shift + `' ORDER BY site COLLATE "C", scheduled_shift_id, path_id COLLATE "C", id LIMIT 100`,
		"the listing by path":        `SELECT id FROM flex_offers WHERE path_id = 'P1' ORDER BY site COLLATE "C", scheduled_shift_id, path_id COLLATE "C", id LIMIT 100`,
		"the listing by kind":        `SELECT id FROM flex_offers WHERE kind = 'VET' ORDER BY site COLLATE "C", scheduled_shift_id, path_id COLLATE "C", id LIMIT 100`,
		"the listing by state":       `SELECT id FROM flex_offers WHERE state = 'OPEN' ORDER BY site COLLATE "C", scheduled_shift_id, path_id COLLATE "C", id LIMIT 100`,
		"the page after a cursor":    `SELECT id FROM flex_offers WHERE (site COLLATE "C", scheduled_shift_id, path_id COLLATE "C", id) > ('WH2', '` + shift + `'::uuid, 'P1', '0194f3c2-7b1a-7c3e-8a5f-000000000000'::uuid) ORDER BY site COLLATE "C", scheduled_shift_id, path_id COLLATE "C", id LIMIT 100`,
	} {
		rows, err := conn.Query(ctx, "EXPLAIN "+q)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var plan strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			plan.WriteString(line + "\n")
		}
		rows.Close()
		if strings.Contains(plan.String(), "Seq Scan on flex_offers") {
			t.Errorf("%s reads the whole table:\n%s", name, plan.String())
		}
	}
}

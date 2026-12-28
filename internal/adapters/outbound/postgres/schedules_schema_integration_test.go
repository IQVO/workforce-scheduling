//go:build integration

package postgres_test

import (
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// Migration 0007 on its own: one step down removes both schedule tables and leaves the earlier tables and their rows
// alone (the extension stays: it is the next migration's to remove), and one step up brings them back with the two
// EXCLUDE constraints that settle the races the aggregate cannot see, and the cascade from a schedule to its rows.
func TestMigration0007StepsDownAndUpWithoutTouchingTheRest(t *testing.T) {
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
	if _, err := conn.Exec(ctx, insertRulesSQL, rulesRow(nil)); err != nil {
		t.Fatal(err)
	}
	// changed because: migrations 0008 to 0013 sit on top of 0007, so seven steps undo 0007 (the evaluated coverage, the regular shift, the flex offers, the time off, the adherence and the coverage first).
	if err := m.Steps(-7); err != nil {
		t.Fatalf("seven steps down: %v", err)
	}
	for _, table := range []string{"work_schedules", "work_schedule_assignments"} {
		if tableExists(ctx, t, conn, table) {
			t.Fatalf("%s survived its down migration", table)
		}
	}
	var rows int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM work_rule_policies`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("the down migration of 0007 touched the earlier tables: %d rows, %v", rows, err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("one step up: %v", err)
	}
	for name, want := range map[string]string{
		"work_schedules_no_overlapping_periods":       "EXCLUDE USING gist (site WITH =, daterange(from_date, to_date, '[]'::text) WITH &&)",
		"work_schedule_assignments_no_double_booking": "EXCLUDE USING gist (associate_id WITH =, tstzrange(shift_start, shift_end, '[)'::text) WITH &&)",
	} {
		var def string
		if err := conn.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = $1`, name).Scan(&def); err != nil || def != want {
			t.Fatalf("constraint %s = %q, %v; want %q", name, def, err, want)
		}
	}
}

// Migration 0006 is the extension and nothing else: going down two steps removes the schedule tables and then the
// extension, going up one brings back the extension alone (no schedule table), and the next step brings the tables.
func TestMigration0006IsTheExtensionAndNothingElse(t *testing.T) {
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
	installed := func() bool {
		var n int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_extension WHERE extname = 'btree_gist'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	if !installed() {
		t.Fatal("btree_gist is not installed after the migrations")
	}
	// changed because: migrations 0008 to 0013 sit on top, so eight steps remove the extension.
	if err := m.Steps(-8); err != nil {
		t.Fatalf("eight steps down: %v", err)
	}
	if installed() || tableExists(ctx, t, conn, "work_schedules") {
		t.Fatal("the extension or the schedule table survived the two down migrations")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("one step up: %v", err)
	}
	if !installed() || tableExists(ctx, t, conn, "work_schedules") {
		t.Fatal("migration 0006 must install the extension and create no table")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("second step up: %v", err)
	}
	if !tableExists(ctx, t, conn, "work_schedule_assignments") {
		t.Fatal("migration 0007 did not create the assignments")
	}
}

const (
	insertScheduleSQL = `INSERT INTO work_schedules (site, from_date, to_date, status, version, late_changes, opened_at, updated_at, published_at)
		VALUES (@site, @from_date::date, @to_date::date, @status, @version, @late_changes, @opened_at::timestamptz, @updated_at::timestamptz, @published_at::timestamptz)`
	insertAssignmentSQL = `INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, intended_path, shift_date, shift_start, shift_end)
		VALUES (@site, @from_date::date, @to_date::date, @associate_id, @shift_id::uuid, @path, @shift_date::date, @shift_start::timestamptz, @shift_end::timestamptz)`
)

func scheduleRow(overrides pgx.NamedArgs) pgx.NamedArgs {
	row := pgx.NamedArgs{
		"site": "WH1", "from_date": "2026-12-21", "to_date": "2027-01-17", "status": "DRAFT", "version": 1, "late_changes": 0,
		"opened_at": "2026-12-20T12:00:00Z", "updated_at": "2026-12-20T12:00:00Z", "published_at": nil,
	}
	for k, v := range overrides {
		row[k] = v
	}
	return row
}

func assignmentRow(overrides pgx.NamedArgs) pgx.NamedArgs {
	row := pgx.NamedArgs{
		"site": "WH1", "from_date": "2026-12-21", "to_date": "2027-01-17", "associate_id": "A1", "shift_id": "0194f3c2-7b1a-7c3e-8a5d-000000000001", "path": "",
		"shift_date": "2026-12-22", "shift_start": "2026-12-22T08:00:00Z", "shift_end": "2026-12-22T16:00:00Z",
	}
	for k, v := range overrides {
		row[k] = v
	}
	return row
}

// The CHECK and EXCLUDE constraints are the last line behind the domain and the repository: a row written by raw SQL
// that breaks one is refused by the database, and the refusal names the constraint.
func TestTheScheduleConstraintsRefuseWhatTheDomainWouldNot(t *testing.T) {
	pool := newLeakSafePool(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, insertScheduleSQL, scheduleRow(nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, insertAssignmentSQL, assignmentRow(nil)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, sql  string
		row        pgx.NamedArgs
		constraint string
		code       string
	}{
		{"the same key", insertScheduleSQL, scheduleRow(nil), "work_schedules_pkey", uniqueViolation},
		{"a period that overlaps", insertScheduleSQL, scheduleRow(pgx.NamedArgs{"from_date": "2027-01-17", "to_date": "2027-01-20"}), "work_schedules_no_overlapping_periods", "23P01"},
		{"a period inside", insertScheduleSQL, scheduleRow(pgx.NamedArgs{"from_date": "2026-12-25", "to_date": "2026-12-26"}), "work_schedules_no_overlapping_periods", "23P01"},
		{"43 days", insertScheduleSQL, scheduleRow(pgx.NamedArgs{"site": "WH2", "to_date": "2027-02-02"}), "work_schedules_period_check", checkViolation},
		{"it ends before it starts", insertScheduleSQL, scheduleRow(pgx.NamedArgs{"site": "WH2", "to_date": "2026-12-20"}), "work_schedules_period_check", checkViolation},
		{"an unknown status", insertScheduleSQL, scheduleRow(pgx.NamedArgs{"site": "WH2", "status": "OPEN"}), "work_schedules_status_check", checkViolation},
		{"a published draft", insertScheduleSQL, scheduleRow(pgx.NamedArgs{"site": "WH2", "status": "PUBLISHED"}), "work_schedules_published_check", checkViolation},
		{"a draft with an instant of publication", insertScheduleSQL, scheduleRow(pgx.NamedArgs{"site": "WH2", "published_at": "2026-12-20T12:00:00Z"}), "work_schedules_published_check", checkViolation},
		{"version 0", insertScheduleSQL, scheduleRow(pgx.NamedArgs{"site": "WH2", "version": 0}), "work_schedules_version_check", checkViolation},
		{"a negative late counter", insertScheduleSQL, scheduleRow(pgx.NamedArgs{"site": "WH2", "late_changes": -1}), "work_schedules_late_changes_check", checkViolation},
		{"updated before opened", insertScheduleSQL, scheduleRow(pgx.NamedArgs{"site": "WH2", "updated_at": "2026-12-20T11:59:59Z"}), "work_schedules_instants_check", checkViolation},
		{"an empty site", insertScheduleSQL, scheduleRow(pgx.NamedArgs{"site": ""}), "work_schedules_site_check", checkViolation},
		{"an assignment twice", insertAssignmentSQL, assignmentRow(nil), "work_schedule_assignments_pkey", uniqueViolation},
		{"the same associate on an overlapping shift of the same schedule", insertAssignmentSQL, assignmentRow(pgx.NamedArgs{
			"shift_id": "0194f3c2-7b1a-7c3e-8a5d-000000000002", "shift_start": "2026-12-22T15:59:00Z", "shift_end": "2026-12-22T20:00:00Z"}), "work_schedule_assignments_no_double_booking", "23P01"},
		{"an assignment of a schedule that does not exist", insertAssignmentSQL, assignmentRow(pgx.NamedArgs{"site": "NOPE", "associate_id": "A9", "shift_id": "0194f3c2-7b1a-7c3e-8a5d-000000000003"}), "work_schedule_assignments_site_from_date_to_date_fkey", "23503"},
		{"a window that ends where it starts", insertAssignmentSQL, assignmentRow(pgx.NamedArgs{
			"shift_id": "0194f3c2-7b1a-7c3e-8a5d-000000000004", "associate_id": "A2", "shift_end": "2026-12-22T08:00:00Z"}), "work_schedule_assignments_window_check", checkViolation},
		{"an empty associate", insertAssignmentSQL, assignmentRow(pgx.NamedArgs{"shift_id": "0194f3c2-7b1a-7c3e-8a5d-000000000005", "associate_id": ""}), "work_schedule_assignments_associate_check", checkViolation},
	} {
		t.Run(tc.name, func(t *testing.T) { expectRefusal(ctx, t, pool, tc.name, tc.sql, tc.row, tc.code, tc.constraint) })
	}
	// A shift that ends when the next one starts is not a double booking, and another associate can share the hours.
	for _, ok := range []pgx.NamedArgs{
		assignmentRow(pgx.NamedArgs{"shift_id": "0194f3c2-7b1a-7c3e-8a5d-000000000006", "shift_start": "2026-12-22T16:00:00Z", "shift_end": "2026-12-22T20:00:00Z"}),
		assignmentRow(pgx.NamedArgs{"shift_id": "0194f3c2-7b1a-7c3e-8a5d-000000000007", "associate_id": "A2"}),
	} {
		if _, err := pool.Exec(ctx, insertAssignmentSQL, ok); err != nil {
			t.Fatalf("a legal assignment was refused: %v", err)
		}
	}
}

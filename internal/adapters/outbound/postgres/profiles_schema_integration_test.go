//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const insertProfileSQL = `INSERT INTO work_profiles (associate_id, home_site, employment, contracted_weekly_minutes, engagement_ends_on, version, registered_at, updated_at)
	VALUES (@id, @site, @employment, @minutes, @ends::date, @version, @registered::timestamptz, @updated::timestamptz)`

func profileRow(overrides pgx.NamedArgs) pgx.NamedArgs {
	row := pgx.NamedArgs{
		"id": "A-1", "site": "WH1", "employment": "EMPLOYEE", "minutes": 2400, "ends": nil, "version": 1,
		"registered": "2026-12-01T12:00:00Z", "updated": "2026-12-01T12:00:00Z",
	}
	for k, v := range overrides {
		row[k] = v
	}
	return row
}

const insertQualificationSQL = `INSERT INTO work_profile_qualifications (associate_id, name, valid_from, valid_until)
	VALUES (@id, @name, @from::date, @until::date)`

func qualificationRow(overrides pgx.NamedArgs) pgx.NamedArgs {
	row := pgx.NamedArgs{"id": "A-1", "name": "pick", "from": "2026-12-01", "until": nil}
	for k, v := range overrides {
		row[k] = v
	}
	return row
}

// Migration 0004 on its own: one step down removes both profile tables and their indexes and leaves the
// earlier tables alone, and one step up brings them back with the indexes of the listing filters.
func TestMigration0004StepsDownAndUpWithoutTouchingTheRest(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	m, err := postgres.Migrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	// changed because: migrations 0005 to 0010 are applied on top of 0004, so 0004 is seven steps from the top;
	// the steps that undo them come first and the work rule, work schedule and coverage tables must be gone with them.
	if err := m.Steps(-7); err != nil {
		t.Fatalf("seven steps down: %v", err)
	}
	conn, ctx := connect(t, dsn)
	for _, table := range []string{"work_profiles", "work_profile_qualifications", "work_rule_policies"} {
		if tableExists(ctx, t, conn, table) {
			t.Fatalf("%s survived its down migration", table)
		}
	}
	for _, table := range []string{"shift_patterns", "scheduled_shifts", "idempotency_keys", "outbox_events"} {
		if !tableExists(ctx, t, conn, table) {
			t.Fatalf("%s was dropped by the down migration of 0004", table)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("one step up: %v", err)
	}
	for index, want := range map[string]string{
		"work_profiles_site":                 "(home_site, associate_id)",
		"work_profiles_employment":           "(employment, associate_id)",
		"work_profile_qualifications_window": "(name, valid_from, valid_until)",
		"work_profile_qualifications_pkey":   "(associate_id, name)",
		"work_profiles_pkey":                 "(associate_id)",
	} {
		var def string
		if err := conn.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = $1`, index).Scan(&def); err != nil || !strings.HasSuffix(def, want) {
			t.Fatalf("index %s = %q, %v; want it to end with %s", index, def, err, want)
		}
	}
}

// The test image is alpine, whose libc sorts bytes whatever the declaration says, so a green contract
// run proves nothing about the collation of the columns: the declaration is pinned here, on both
// tables, for the key and for the qualification name (binding carry of the profile model).
func TestTheKeyAndNameColumnsOfTheProfileTablesAreCollatedByByte(t *testing.T) {
	conn, ctx := connect(t, pgtest.URL(t))
	for _, c := range []struct{ table, column string }{
		{"work_profiles", "associate_id"}, {"work_profiles", "home_site"},
		{"work_profile_qualifications", "associate_id"}, {"work_profile_qualifications", "name"},
	} {
		var got *string
		if err := conn.QueryRow(ctx, `SELECT collation_name FROM information_schema.columns WHERE table_name = $1 AND column_name = $2`, c.table, c.column).Scan(&got); err != nil || got == nil || *got != "C" {
			t.Fatalf("%s.%s collation = %v, %v; want C", c.table, c.column, got, err)
		}
	}
	for _, c := range []struct{ column, dataType string }{
		{"registered_at", "timestamp with time zone"}, {"updated_at", "timestamp with time zone"}, {"engagement_ends_on", "date"},
		{"version", "bigint"}, {"contracted_weekly_minutes", "integer"},
	} {
		var got string
		if err := conn.QueryRow(ctx, `SELECT data_type FROM information_schema.columns WHERE table_name = 'work_profiles' AND column_name = $1`, c.column).Scan(&got); err != nil || got != c.dataType {
			t.Fatalf("work_profiles.%s is %q, %v; want %s", c.column, got, err, c.dataType)
		}
	}
	for _, c := range []string{"valid_from", "valid_until"} {
		var got string
		if err := conn.QueryRow(ctx, `SELECT data_type FROM information_schema.columns WHERE table_name = 'work_profile_qualifications' AND column_name = $1`, c).Scan(&got); err != nil || got != "date" {
			t.Fatalf("work_profile_qualifications.%s is %q, %v; want date", c, got, err)
		}
	}
}

func profileChecks() []badRow {
	return []badRow{
		{"empty id", pgx.NamedArgs{"id": ""}, "work_profiles_associate_id_check"},
		{"id of 65 bytes", pgx.NamedArgs{"id": strings.Repeat("a", 65)}, "work_profiles_associate_id_check"},
		{"id of 33 two-byte runes", pgx.NamedArgs{"id": strings.Repeat("é", 33)}, "work_profiles_associate_id_check"},
		{"empty site", pgx.NamedArgs{"site": ""}, "work_profiles_home_site_check"},
		{"site of 65 bytes", pgx.NamedArgs{"site": strings.Repeat("S", 65)}, "work_profiles_home_site_check"},
		{"unknown employment", pgx.NamedArgs{"employment": "CONTRACTOR"}, "work_profiles_employment_check"},
		{"lower case employment", pgx.NamedArgs{"employment": "employee"}, "work_profiles_employment_check"},
		{"negative minutes", pgx.NamedArgs{"minutes": -1}, "work_profiles_minutes_check"},
		{"4201 minutes", pgx.NamedArgs{"minutes": 4201}, "work_profiles_minutes_check"},
		{"an employee with an end date", pgx.NamedArgs{"ends": "2027-01-31"}, "work_profiles_engagement_check"},
		{"an agency worker without an end date", pgx.NamedArgs{"employment": "AGENCY"}, "work_profiles_engagement_check"},
		{"version zero", pgx.NamedArgs{"version": 0}, "work_profiles_version_check"},
		{"updated before registered", pgx.NamedArgs{"updated": "2026-12-01T11:59:59Z"}, "work_profiles_instants_check"},
	}
}

func qualificationChecks() []badRow {
	return []badRow{
		{"empty name", pgx.NamedArgs{"name": ""}, "work_profile_qualifications_name_check"},
		{"name of 65 bytes", pgx.NamedArgs{"name": strings.Repeat("n", 65)}, "work_profile_qualifications_name_check"},
		{"name of 33 two-byte runes", pgx.NamedArgs{"name": strings.Repeat("é", 33)}, "work_profile_qualifications_name_check"},
		{"valid until before valid from", pgx.NamedArgs{"until": "2026-11-30"}, "work_profile_qualifications_window_check"},
	}
}

// Every CHECK of the profile tables refuses a row written by raw SQL, with the constraint that says why,
// and the boundary values of each are accepted.
func TestProfileChecksRefuseBadRowsWrittenBySQL(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	if _, err := pool.Exec(ctx, insertProfileSQL, profileRow(nil)); err != nil {
		t.Fatalf("the baseline profile row must be accepted: %v", err)
	}
	if _, err := pool.Exec(ctx, insertQualificationSQL, qualificationRow(nil)); err != nil {
		t.Fatalf("the baseline qualification row must be accepted: %v", err)
	}
	for _, c := range profileChecks() {
		row := profileRow(c.row)
		if _, ok := c.row["id"]; !ok {
			row["id"] = "A-2"
		}
		expectRefusal(ctx, t, pool, "profile: "+c.name, insertProfileSQL, row, checkViolation, c.constraint)
	}
	for _, c := range qualificationChecks() {
		row := qualificationRow(c.row)
		if _, ok := c.row["name"]; !ok {
			row["name"] = "pack"
		}
		expectRefusal(ctx, t, pool, "qualification: "+c.name, insertQualificationSQL, row, checkViolation, c.constraint)
	}
	for name, row := range map[string]pgx.NamedArgs{
		"id of 64 bytes":                    {"id": strings.Repeat("a", 64)},
		"id of 32 two-byte runes":           {"id": strings.Repeat("é", 32)},
		"zero minutes":                      {"id": "B-1", "minutes": 0},
		"4200 minutes":                      {"id": "B-2", "minutes": 4200},
		"an agency worker with an end date": {"id": "B-3", "employment": "AGENCY", "ends": "2027-01-31"},
		"updated at the very instant":       {"id": "B-4", "updated": "2026-12-01T12:00:00Z"},
		"site of 64 bytes":                  {"id": "B-5", "site": strings.Repeat("S", 64)},
	} {
		if _, err := pool.Exec(ctx, insertProfileSQL, profileRow(row)); err != nil {
			t.Fatalf("%s must be accepted: %v", name, err)
		}
	}
	for name, row := range map[string]pgx.NamedArgs{
		"name of 64 bytes":                     {"name": strings.Repeat("n", 64)},
		"name of 32 two-byte runes":            {"name": strings.Repeat("é", 32)},
		"a window of one day":                  {"name": "one-day", "until": "2026-12-01"},
		"a name that differs in case only":     {"name": "Pick"},
		"a name that differs in normalisation": {"name": "cafe\u0301"},
	} {
		if _, err := pool.Exec(ctx, insertQualificationSQL, qualificationRow(row)); err != nil {
			t.Fatalf("%s must be accepted: %v", name, err)
		}
	}
}

// The keys refuse duplicates written by raw SQL, a qualification needs its profile, and removing a
// profile removes its qualifications.
func TestProfileKeysAndTheForeignKeyHoldAtTheDatabase(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	if _, err := pool.Exec(ctx, insertProfileSQL, profileRow(nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, insertQualificationSQL, qualificationRow(nil)); err != nil {
		t.Fatal(err)
	}
	expectRefusal(ctx, t, pool, "same associate", insertProfileSQL, profileRow(nil), uniqueViolation, "work_profiles_pkey")
	expectRefusal(ctx, t, pool, "same qualification of one associate", insertQualificationSQL, qualificationRow(nil), uniqueViolation, "work_profile_qualifications_pkey")
	expectRefusal(ctx, t, pool, "a qualification of nobody", insertQualificationSQL, qualificationRow(pgx.NamedArgs{"id": "nobody"}), "23503", "work_profile_qualifications_associate_id_fkey")
	if _, err := pool.Exec(ctx, insertProfileSQL, profileRow(pgx.NamedArgs{"id": "a-1"})); err != nil {
		t.Fatalf("an id that differs in case only is another associate: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM work_profiles WHERE associate_id = 'A-1'`); err != nil {
		t.Fatal(err)
	}
	if n := pgtest.Count(t, pool, "work_profile_qualifications"); n != 0 {
		t.Fatalf("%d qualification rows survived their profile", n)
	}
}

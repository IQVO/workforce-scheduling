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

// changed because: migration 0009 adds the attendance copy and the adherence, migration 0010 the time off requests and migration 0011 the flex offers and their
// acceptances, so the schema now holds seventeen tables.
var allTables = []string{"shift_patterns", "scheduled_shifts", "idempotency_keys", "outbox_events", "work_profiles", "work_profile_qualifications", "work_rule_policies", "work_schedules", "work_schedule_assignments", "labour_plan_requirements", "coverage", "consumed_events", "attendance_records", "schedule_adherence", "time_off_requests", "flex_offers", "flex_offer_acceptances"}

// latestMigration is the version of the newest migration pair in migrations/.
// changed because: migration 0011 is the newest pair now.
const latestMigration = 12

func tableExists(ctx context.Context, t *testing.T, conn *pgx.Conn, table string) bool {
	t.Helper()
	var reg *string
	if err := conn.QueryRow(ctx, `SELECT to_regclass($1)::text`, "public."+table).Scan(&reg); err != nil {
		t.Fatalf("probe %s: %v", table, err)
	}
	return reg != nil
}

func TestMigrationsApplyAndAreIdempotent(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatalf("second run must be a no-op: %v", err)
	}
	conn, ctx := connect(t, dsn)
	for _, table := range allTables {
		if !tableExists(ctx, t, conn, table) {
			t.Fatalf("table %s missing after migration", table)
		}
	}
	var version int
	if err := conn.QueryRow(ctx, `SELECT version FROM schema_migrations`).Scan(&version); err != nil || version != latestMigration {
		t.Fatalf("schema_migrations version = %d %v, want %d", version, err, latestMigration)
	}
}

func TestMigrationsGoUpDownUp(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	m, err := postgres.Migrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Down(); err != nil {
		t.Fatalf("down: %v", err)
	}
	_, _ = m.Close()
	conn, ctx := connect(t, dsn)
	for _, table := range allTables {
		if tableExists(ctx, t, conn, table) {
			t.Fatalf("table %s survived the down migration", table)
		}
	}
	var leftovers int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relname <> 'schema_migrations' AND c.relname NOT LIKE 'schema_migrations_%'`).Scan(&leftovers); err != nil || leftovers != 0 {
		t.Fatalf("the down migration left %d relations behind: %v", leftovers, err)
	}
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatalf("up again after down: %v", err)
	}
	for _, table := range allTables {
		if !tableExists(ctx, t, conn, table) {
			t.Fatalf("table %s missing after the second up", table)
		}
	}
}

// The schema carries the backstops the design relies on: the natural key as a unique
// constraint over (site, date, code), the keyset index in its sort order, byte-order collation
// on the codes, and the timestamptz columns that hold the instants.
func TestMigrationsCarryTheDesignedBackstops(t *testing.T) {
	conn, ctx := connect(t, pgtest.URL(t))
	var def string
	if err := conn.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = 'scheduled_shifts_natural_key'`).Scan(&def); err != nil || def != "UNIQUE (site, shift_date, code)" {
		t.Fatalf("natural key constraint = %q, %v", def, err)
	}
	var indexdef string
	if err := conn.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'scheduled_shifts_keyset'`).Scan(&indexdef); err != nil || !strings.HasSuffix(indexdef, "(site, shift_date, start_at, id)") {
		t.Fatalf("keyset index = %q, %v", indexdef, err)
	}
	for _, c := range []struct{ table, column, collation string }{
		{"shift_patterns", "site", "C"}, {"shift_patterns", "code", "C"}, {"scheduled_shifts", "site", "C"}, {"scheduled_shifts", "code", "C"},
	} {
		var got *string
		if err := conn.QueryRow(ctx, `SELECT collation_name FROM information_schema.columns WHERE table_name = $1 AND column_name = $2`, c.table, c.column).Scan(&got); err != nil || got == nil || *got != c.collation {
			t.Fatalf("%s.%s collation = %v, %v; want %s", c.table, c.column, got, err, c.collation)
		}
	}
	for _, c := range []struct{ column, dataType string }{
		{"start_at", "timestamp with time zone"}, {"end_at", "timestamp with time zone"}, {"shift_date", "date"},
		{"start_offset_seconds", "integer"}, {"end_offset_seconds", "integer"},
	} {
		var got string
		if err := conn.QueryRow(ctx, `SELECT data_type FROM information_schema.columns WHERE table_name = 'scheduled_shifts' AND column_name = $1`, c.column).Scan(&got); err != nil || got != c.dataType {
			t.Fatalf("scheduled_shifts.%s is %q, %v; want %s", c.column, got, err, c.dataType)
		}
	}
}

// Migration 0002 on its own: one step down removes the idempotency table and leaves the calendar
// tables and their rows alone, and one step up brings it back.
func TestMigration0002StepsDownAndUpWithoutTouchingTheCalendar(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	m, err := postgres.Migrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	// changed because: migration 0003 and 0004 come after it, so the test first goes to version 2.
	if err := m.Migrate(2); err != nil {
		t.Fatalf("down to 2: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("one step down: %v", err)
	}
	conn, ctx := connect(t, dsn)
	if tableExists(ctx, t, conn, "idempotency_keys") {
		t.Fatal("idempotency_keys survived its down migration")
	}
	for _, table := range []string{"shift_patterns", "scheduled_shifts"} {
		if !tableExists(ctx, t, conn, table) {
			t.Fatalf("%s was dropped by the down migration of 0002", table)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("one step up: %v", err)
	}
	if !tableExists(ctx, t, conn, "idempotency_keys") {
		t.Fatal("idempotency_keys missing after the up migration")
	}
}

// Migration 0003 on its own: one step down removes the outbox table and its indexes and leaves every
// earlier table alone, and one step up brings it back with the three partial indexes the relay and the
// purge rely on.
func TestMigration0003StepsDownAndUpWithoutTouchingTheRest(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	m, err := postgres.Migrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	// changed because: migration 0004 is the newest pair now, so the test first goes to version 3.
	if err := m.Migrate(3); err != nil {
		t.Fatalf("down to 3: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("one step down: %v", err)
	}
	conn, ctx := connect(t, dsn)
	if tableExists(ctx, t, conn, "outbox_events") {
		t.Fatal("outbox_events survived its down migration")
	}
	for _, table := range []string{"shift_patterns", "scheduled_shifts", "idempotency_keys"} {
		if !tableExists(ctx, t, conn, table) {
			t.Fatalf("%s was dropped by the down migration of 0003", table)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("one step up: %v", err)
	}
	for _, index := range []string{"outbox_events_unpublished", "outbox_events_unpublished_key", "outbox_events_published_at"} {
		var pred *string
		if err := conn.QueryRow(ctx, `SELECT pg_get_expr(i.indpred, i.indrelid) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = $1`, index).Scan(&pred); err != nil || pred == nil {
			t.Fatalf("index %s is missing or not partial: %v", index, err)
		}
	}
}

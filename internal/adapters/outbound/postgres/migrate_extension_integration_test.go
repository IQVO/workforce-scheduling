//go:build integration

package postgres_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// lowPrivilegeDSN creates a role that may connect and use the schema but not create extensions (no CREATE on the
// database) and returns the DSN of that role on the database of dsn.
func lowPrivilegeDSN(ctx context.Context, t *testing.T, conn *pgx.Conn, dsn string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	database := u.Path[1:]
	role := "lowpriv_" + database // roles belong to the cluster, not to the database: one per test database, so a repeated run finds none
	for _, q := range []string{
		`CREATE ROLE ` + role + ` LOGIN PASSWORD 'pw'`,
		`REVOKE CREATE ON DATABASE ` + database + ` FROM PUBLIC`,
		`GRANT CONNECT ON DATABASE ` + database + ` TO ` + role,
		`GRANT ALL ON SCHEMA public TO ` + role,
	} {
		if _, err := conn.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	u.User = url.UserPassword(role, "pw")
	return u.String()
}

// A role that may not create extensions: the first boot fails on migration 0006 alone, naming the extension, and the
// schedule schema of 0007 is not started; the second boot says the database is dirty at 6; the recovery the operator
// follows (create the extension as the owner, force the version back to 5, boot again) ends with the schema in place.
func TestAMissingRightToCreateTheExtensionLeavesOnlyTheExtensionStepDirty(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	conn, ctx := connect(t, dsn)
	low := lowPrivilegeDSN(ctx, t, conn, dsn)
	first := postgres.RunMigrations(low)
	if first == nil || !strings.Contains(first.Error(), "permission denied to create extension") || !strings.Contains(first.Error(), "btree_gist") {
		t.Fatalf("first boot = %v, want the permission denied to create the extension btree_gist", first)
	}
	if second := postgres.RunMigrations(low); second == nil || !strings.Contains(second.Error(), "Dirty database version 6") {
		t.Fatalf("second boot = %v, want the dirty database at version 6", second)
	}
	if tableExists(ctx, t, conn, "work_schedules") {
		t.Fatal("the schedule schema was started although the extension step failed")
	}
	// the recovery: the owner creates the extension, the version goes back to 5, the service boots
	if _, err := conn.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS btree_gist`); err != nil {
		t.Fatal(err)
	}
	m, err := postgres.Migrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Force(5); err != nil {
		t.Fatalf("force 5: %v", err)
	}
	_, _ = m.Close()
	if err := postgres.RunMigrations(low); err != nil {
		t.Fatalf("boot after the recovery: %v", err)
	}
	var version int
	var dirty bool
	if err := conn.QueryRow(ctx, `SELECT version, dirty FROM schema_migrations`).Scan(&version, &dirty); err != nil || version != latestMigration || dirty {
		t.Fatalf("schema_migrations = %d dirty=%v, %v; want %d clean", version, dirty, err, latestMigration)
	}
	if !tableExists(ctx, t, conn, "work_schedule_assignments") {
		t.Fatal("the schedule schema is missing after the recovery")
	}
}

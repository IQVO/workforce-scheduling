//go:build integration

package postgres_test

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// Every CHECK of the schedule tables refuses its first bad value, named by the constraint that did: the longest period
// (42 days) is stored and 43 is not, the status is one of two values, and the three text limits are octets (64 is
// stored, 65 is not).
func TestEveryScheduleCheckRefusesItsFirstBadValue(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	conn, ctx := connect(t, dsn)
	sched := func(site, from, to, status string) error {
		published := "NULL"
		if status == "PUBLISHED" {
			published = "now()"
		}
		_, err := conn.Exec(ctx, `INSERT INTO work_schedules (site, from_date, to_date, status, version, late_changes, opened_at, updated_at, published_at)
			VALUES ($1, $2::date, $3::date, $4, 1, 0, now(), now(), `+published+`)`, site, from, to, status)
		return err
	}
	want := func(err error, constraint string) {
		t.Helper()
		pg, ok := err.(*pgconn.PgError)
		if !ok || pg.ConstraintName != constraint {
			t.Fatalf("error = %v, want the constraint %s", err, constraint)
		}
	}
	if err := sched("S1", "2026-12-21", "2027-01-31", "DRAFT"); err != nil {
		t.Fatalf("a period of 42 days: %v", err)
	}
	want(sched("S2", "2026-12-21", "2027-02-01", "DRAFT"), "work_schedules_period_check")
	for _, status := range []string{"OPEN", "X", "draft"} {
		want(sched("S3", "2026-12-21", "2026-12-21", status), "work_schedules_status_check")
	}
	want(sched(strings.Repeat("s", 65), "2026-12-21", "2026-12-22", "DRAFT"), "work_schedules_site_check")
	if err := sched(strings.Repeat("s", 64), "2026-12-21", "2026-12-22", "DRAFT"); err != nil {
		t.Fatalf("a site of 64 bytes: %v", err)
	}
	insert := func(associate, path string) error {
		_, err := conn.Exec(ctx, `INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, intended_path, shift_date, shift_start, shift_end)
			VALUES ('S1', '2026-12-21', '2027-01-31', $1, gen_random_uuid(), $2, '2026-12-22', '2026-12-22 08:00+00', '2026-12-22 16:00+00')`, associate, path)
		return err
	}
	if err := insert(strings.Repeat("a", 64), strings.Repeat("p", 64)); err != nil {
		t.Fatalf("an associate and a path of 64 bytes: %v", err)
	}
	want(insert(strings.Repeat("b", 65), ""), "work_schedule_assignments_associate_check")
	want(insert("c", strings.Repeat("p", 65)), "work_schedule_assignments_path_check")
}

// The assignments belong to the schedule row and go with it: deleting a schedule deletes its assignments.
func TestDeletingAScheduleDeletesItsAssignments(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	conn, ctx := connect(t, dsn)
	if _, err := conn.Exec(ctx, `INSERT INTO work_schedules VALUES ('S1', '2026-12-21', '2026-12-27', 'DRAFT', 1, 0, now(), now(), NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, intended_path, shift_date, shift_start, shift_end)
		VALUES ('S1', '2026-12-21', '2026-12-27', 'a', gen_random_uuid(), '', '2026-12-22', '2026-12-22 08:00+00', '2026-12-22 16:00+00')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `DELETE FROM work_schedules`); err != nil {
		t.Fatalf("the delete of a schedule with assignments: %v", err)
	}
	var left int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM work_schedule_assignments`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d assignments left, %v", left, err)
	}
}

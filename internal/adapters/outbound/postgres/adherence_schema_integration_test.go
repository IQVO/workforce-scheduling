//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

const adherenceShift = "0194f3c2-7b1a-7c3e-8a5d-000000000002"

// Migration 0009 on its own: one step down removes both tables and their indexes and leaves the earlier tables alone, and
// one step up brings them back with the partial indexes of the sweeper and of the unmatched read.
func TestMigration0009StepsDownAndUpWithoutTouchingTheRest(t *testing.T) {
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
	for _, table := range []string{"attendance_records", "schedule_adherence"} {
		if tableExists(ctx, t, conn, table) {
			t.Fatalf("%s survived its down migration", table)
		}
	}
	for _, table := range []string{"coverage", "consumed_events", "work_schedules", "work_schedule_assignments"} {
		if !tableExists(ctx, t, conn, table) {
			t.Fatalf("%s was dropped by the down migration of 0009", table)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("one step up: %v", err)
	}
	for index, want := range map[string]string{
		"attendance_records_unmatched": "(event_id) WHERE (site IS NULL)",
		"schedule_adherence_due":       "(scheduled_start, scheduled_shift_id, associate_id) WHERE (status = 'pending'::text)",
		"schedule_adherence_by_site":   "(site, scheduled_shift_id, associate_id)",
	} {
		var def string
		if err := conn.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = $1`, index).Scan(&def); err != nil || !strings.HasSuffix(def, want) {
			t.Fatalf("index %s = %q, %v; want it to end with %s", index, def, err, want)
		}
	}
}

// The assignments of the schedules that are published when 0009 runs get a pending row when their shift has not started;
// a started window, a draft and an assignment of nobody get none.
func TestMigration0009OpensPendingRowsForTheSchedulesPublishedAlready(t *testing.T) {
	dsn := pgtest.EmptyURL(t)
	m, err := postgres.Migrator(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Close() }()
	if err := m.Migrate(8); err != nil {
		t.Fatal(err)
	}
	conn, ctx := connect(t, dsn)
	for _, sql := range []string{
		`INSERT INTO work_schedules (site, from_date, to_date, status, version, late_changes, opened_at, updated_at, published_at)
		 VALUES ('WH1', '2036-01-01', '2036-01-31', 'PUBLISHED', 2, 0, now(), now(), now()), ('WH1', '2036-02-01', '2036-02-28', 'DRAFT', 1, 0, now(), now(), NULL),
		        ('WH1', '2001-01-01', '2001-01-31', 'PUBLISHED', 2, 0, now(), now(), now())`,
		`INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, shift_date, shift_start, shift_end) VALUES
		 ('WH1', '2036-01-01', '2036-01-31', 'A1', '` + adherenceShift + `', '2036-01-05', '2036-01-05T08:00:00Z', '2036-01-05T16:00:00Z'),
		 ('WH1', '2036-02-01', '2036-02-28', 'A2', '0194f3c2-7b1a-7c3e-8a5d-000000000003', '2036-02-05', '2036-02-05T08:00:00Z', '2036-02-05T16:00:00Z'),
		 ('WH1', '2001-01-01', '2001-01-31', 'A3', '0194f3c2-7b1a-7c3e-8a5d-000000000004', '2001-01-05', '2001-01-05T08:00:00Z', '2001-01-05T16:00:00Z')`,
	} {
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("one step up: %v", err)
	}
	rows, err := conn.Query(ctx, `SELECT associate_id, site, status, version, minutes_late FROM schedule_adherence ORDER BY associate_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var who, site, status string
		var version int64
		var late int
		if err := rows.Scan(&who, &site, &status, &version, &late); err != nil {
			t.Fatal(err)
		}
		got = append(got, who+"/"+site+"/"+status+"/"+string(rune('0'+version))+"/"+string(rune('0'+late)))
	}
	if strings.Join(got, ",") != "A1/WH1/pending/1/0" {
		t.Fatalf("the backfill = %v, want only the future assignment of the published schedule", got)
	}
}

// The tables refuse what the domain would.
func TestTheAdherenceTablesRefuseWhatTheDomainRefuses(t *testing.T) {
	conn, ctx := connect(t, pgtest.URL(t))
	const head = `INSERT INTO schedule_adherence (scheduled_shift_id, associate_id, site, from_date, to_date, shift_date, scheduled_start, scheduled_end, status, started_at, ended_at, minutes_late, minutes_early, evaluated_at, version, last_missed_announced) VALUES `
	cases := map[string]string{
		"a status nobody knows":           `'absent', NULL, NULL, 0, 0, now(), 1, NULL`,
		"on time with no start":           `'on_time', NULL, NULL, 0, 0, now(), 1, NULL`,
		"a start on a pending row":        `'pending', '2036-01-05T08:00:00Z', NULL, 0, 0, now(), 1, NULL`,
		"an end without a start":          `'no_show', NULL, '2036-01-05T16:00:00Z', 0, 0, now(), 1, 'no_show'`,
		"late and never announced":        `'late', '2036-01-05T08:30:00Z', NULL, 30, 0, now(), 1, NULL`,
		"minutes on a cancelled row":      `'cancelled', NULL, NULL, 5, 0, now(), 1, NULL`,
		"a negative minute":               `'on_time', '2036-01-05T08:00:00Z', NULL, -1, 0, now(), 1, NULL`,
		"a version of zero":               `'pending', NULL, NULL, 0, 0, now(), 0, NULL`,
		"an announcement nobody can make": `'pending', NULL, NULL, 0, 0, now(), 1, 'on_time'`,
	}
	for name, rest := range cases {
		if _, err := conn.Exec(ctx, head+`('`+adherenceShift+`', 'A1', 'WH1', '2036-01-01', '2036-01-31', '2036-01-05', '2036-01-05T08:00:00Z', '2036-01-05T16:00:00Z', `+rest+`)`); err == nil {
			t.Errorf("%s: the adherence table took it", name)
		}
	}
	facts := map[string][]any{
		"a kind nobody knows":  {"e1", "A1", "WH1", "paused"},
		"an associate of none": {"e2", "", "WH1", "started"},
		"a site of none":       {"e3", "A1", "", "started"},
		"an id of none":        {"", "A1", "WH1", "started"},
	}
	for name, args := range facts {
		if _, err := conn.Exec(ctx, `INSERT INTO attendance_records (event_id, associate_id, site, kind, occurred_at, received_at) VALUES ($1, $2, $3, $4, now(), now())`, args...); err == nil {
			t.Errorf("%s: the attendance table took it", name)
		}
	}
}

// A write the data itself makes impossible is the store's refusal (the consumer parks the message at once); one that cannot
// reach the store is not, and the message is retried.
func TestTheAttendanceCopySaysWhichFailuresAreTheDatas(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.NewPool(t)
	repo := postgres.NewAttendanceRepo(pool)
	at := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	ok := adherence.Record{ID: "att-1", Associate: "A1", Site: "WH1", Kind: adherence.Started, At: at}
	if err := repo.Record(ctx, ok, at); err != nil {
		t.Fatal(err)
	}
	bad := ok
	bad.ID, bad.Associate = "att-2", "A\x001" // a NUL byte in a text value: class 22 (data exception)
	if err := repo.Record(ctx, bad, at); !errors.Is(err, ports.ErrStoreRejected) {
		t.Fatalf("a value the database cannot hold = %v, want ErrStoreRejected", err)
	}
	bad.Associate, bad.Kind = "A1", "paused" // the check of the kind: class 23
	if err := repo.Record(ctx, bad, at); !errors.Is(err, ports.ErrStoreRejected) {
		t.Fatalf("a value the table refuses = %v, want ErrStoreRejected", err)
	}
	pool.Close()
	ok.ID = "att-3"
	if err := repo.Record(ctx, ok, at); err == nil || errors.Is(err, ports.ErrStoreRejected) {
		t.Fatalf("a closed pool = %v: it is the environment's failure, not the data's", err)
	}
}

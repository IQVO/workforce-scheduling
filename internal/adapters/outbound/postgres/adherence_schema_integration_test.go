//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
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
	// changed because: migrations 0010 and 0011 sit on top of 0009, so the test first goes to version 9.
	if err := m.Migrate(9); err != nil {
		t.Fatalf("down to 9: %v", err)
	}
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

// constraintOf is the name of the constraint a refused statement broke, or "" when it was accepted or broke none.
func constraintOf(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.ConstraintName
	}
	return ""
}

// The tables refuse what the domain would, each by the constraint that was written for it, and take what the domain writes.
func TestTheAdherenceTablesRefuseWhatTheDomainRefuses(t *testing.T) {
	conn, ctx := connect(t, pgtest.URL(t))
	const head = `INSERT INTO schedule_adherence (scheduled_shift_id, associate_id, site, from_date, to_date, shift_date, scheduled_start, scheduled_end, status, started_at, ended_at, minutes_late, minutes_early, evaluated_at, version, last_missed_announced) VALUES `
	insert := func(who, rest string) error {
		_, err := conn.Exec(ctx, head+`('`+adherenceShift+`', '`+who+`', 'WH1', '2036-01-01', '2036-01-31', '2036-01-05', '2036-01-05T08:00:00Z', '2036-01-05T16:00:00Z', `+rest+`)`)
		return err
	}
	cases := map[string]struct{ rest, constraint string }{
		"a status nobody knows":           {`'absent', NULL, NULL, 0, 0, now(), 1, NULL`, "schedule_adherence_status_check"},
		"on time with no start":           {`'on_time', NULL, NULL, 0, 0, now(), 1, NULL`, "schedule_adherence_started_check"},
		"a start on a pending row":        {`'pending', '2036-01-05T08:00:00Z', NULL, 0, 0, now(), 1, NULL`, "schedule_adherence_started_check"},
		"an end without a start":          {`'no_show', NULL, '2036-01-05T16:00:00Z', 0, 0, now(), 1, 'no_show'`, "schedule_adherence_ended_check"},
		"late and never announced":        {`'late', '2036-01-05T08:30:00Z', NULL, 30, 0, now(), 1, NULL`, "schedule_adherence_missed_check"},
		"minutes on a cancelled row":      {`'cancelled', NULL, NULL, 5, 0, now(), 1, NULL`, "schedule_adherence_cancelled_check"},
		"a negative minute":               {`'on_time', '2036-01-05T08:00:00Z', NULL, -1, 0, now(), 1, NULL`, "schedule_adherence_minutes_check"},
		"a version of zero":               {`'pending', NULL, NULL, 0, 0, now(), 0, NULL`, "schedule_adherence_version_check"},
		"an announcement nobody can make": {`'pending', NULL, NULL, 0, 0, now(), 1, 'on_time'`, "schedule_adherence_announced_check"},
		"a no show that was minutes late": {`'no_show', NULL, NULL, 45, 0, now(), 1, 'no_show'`, "schedule_adherence_minutes_late_check"},
		"a pending row that left early":   {`'pending', NULL, NULL, 0, 300, now(), 1, NULL`, "schedule_adherence_minutes_early_check"},
		"minutes early with no end":       {`'on_time', '2036-01-05T08:00:00Z', NULL, 0, 90, now(), 1, NULL`, "schedule_adherence_minutes_early_check"},
		"an early leave with no end":      {`'early_leave', '2036-01-05T08:00:00Z', NULL, 0, 0, now(), 1, NULL`, "schedule_adherence_early_leave_check"},
		"an end before its start":         {`'on_time', '2036-01-05T08:00:00Z', '2036-01-05T07:00:00Z', 0, 0, now(), 1, NULL`, "schedule_adherence_order_check"},
	}
	for name, c := range cases {
		if got := constraintOf(insert("A1", c.rest)); got != c.constraint {
			t.Errorf("%s: refused by %q, want %q", name, got, c.constraint)
		}
	}
	// what the domain writes is taken: every status, with the facts its verdict rests on
	for i, rest := range []string{
		`'pending', NULL, NULL, 0, 0, now(), 1, NULL`,
		`'cancelled', NULL, NULL, 0, 0, now(), 2, NULL`,
		`'no_show', NULL, NULL, 0, 0, now(), 2, 'no_show'`,
		`'on_time', '2036-01-05T08:05:00Z', NULL, 5, 0, now(), 2, NULL`,
		`'on_time', '2036-01-05T08:05:00Z', '2036-01-05T16:05:00Z', 5, 0, now(), 3, NULL`,
		`'late', '2036-01-05T08:30:00Z', '2036-01-05T16:00:00Z', 30, 0, now(), 2, 'late'`,
		`'early_leave', '2036-01-05T08:00:00Z', '2036-01-05T12:00:00Z', 0, 240, now(), 3, NULL`,
		`'on_time', '2036-01-05T08:00:00Z', '2036-01-05T08:00:00Z', 0, 480, now(), 3, NULL`,
	} {
		if err := insert(fmt.Sprintf("OK%d", i), rest); err != nil {
			t.Errorf("a row the domain writes was refused: %s: %v", rest, err)
		}
	}
	facts := map[string]struct {
		args       []any
		constraint string
	}{
		"a kind nobody knows":    {[]any{"e1", "A1", "WH1", "paused", "2026-12-21T09:00:00Z"}, "attendance_records_kind_check"},
		"an associate of none":   {[]any{"e2", "", "WH1", "started", "2026-12-21T09:00:00Z"}, "attendance_records_associate_check"},
		"a site of none":         {[]any{"e3", "A1", "", "started", "2026-12-21T09:00:00Z"}, "attendance_records_site_check"},
		"an id of none":          {[]any{"", "A1", "WH1", "started", "2026-12-21T09:00:00Z"}, "attendance_records_event_check"},
		"an instant of infinity": {[]any{"e4", "A1", "WH1", "started", "infinity"}, "attendance_records_instants_check"},
		"an instant before all":  {[]any{"e5", "A1", "WH1", "started", "-infinity"}, "attendance_records_instants_check"},
	}
	for name, c := range facts {
		_, err := conn.Exec(ctx, `INSERT INTO attendance_records (event_id, associate_id, site, kind, occurred_at, received_at) VALUES ($1, $2, $3, $4, $5::timestamptz, now())`, c.args...)
		if got := constraintOf(err); got != c.constraint {
			t.Errorf("%s: refused by %q, want %q", name, got, c.constraint)
		}
	}
	if _, err := conn.Exec(ctx, `INSERT INTO attendance_records (event_id, associate_id, site, kind, occurred_at, received_at) VALUES ('ok', 'A1', NULL, 'started', '0001-01-02T00:00:00Z', now())`); err != nil {
		t.Errorf("a fact with no site and an old instant is taken: %v", err)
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

// countingSink counts what a unit of work appended.
type countingSink struct{ n int }

func (c *countingSink) Append(_ context.Context, evs ...calendar.Event) error {
	c.n += len(evs)
	return nil
}

// The migration leaves out the assignments whose window had started, and the first amendment of that schedule, weeks later,
// does not create them: no row, no event. A row the migration did create goes on being judged.
func TestTheFirstAmendmentAfterTheMigrationAnnouncesNothingForWhatItLeftOut(t *testing.T) {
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
		 VALUES ('WH1', '2036-01-01', '2036-01-31', 'PUBLISHED', 2, 0, now(), now(), now()), ('WH1', '2001-01-01', '2001-01-31', 'PUBLISHED', 2, 0, now(), now(), now())`,
		`INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, shift_date, shift_start, shift_end) VALUES
		 ('WH1', '2036-01-01', '2036-01-31', 'A1', '` + adherenceShift + `', '2036-01-05', '2036-01-05T08:00:00Z', '2036-01-05T16:00:00Z'),
		 ('WH1', '2001-01-01', '2001-01-31', 'A3', '0194f3c2-7b1a-7c3e-8a5d-000000000004', '2001-01-05', '2001-01-05T08:00:00Z', '2001-01-05T16:00:00Z')`,
	} {
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("one step up: %v", err)
	}
	pool := pgtest.Open(t, dsn)
	sink := &countingSink{}
	cfg := adherence.DefaultConfig()
	cfg.FactsCollected = true
	projector := usecases.NewAdherenceProjector(postgres.NewAdherenceStore(pool), sink, cfg)
	uow := postgres.NewUnitOfWork(pool)
	amend := func(site, from, to string, now time.Time) {
		t.Helper()
		f, _ := shared.ParseLocalDate(from)
		l, _ := shared.ParseLocalDate(to)
		if err := uow.Do(ctx, func(ctx context.Context) error {
			return projector.ForSchedule(ctx, schedule.ScheduleKey{Site: shared.SiteCode(site), From: f, To: l}, now)
		}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(where string) int {
		var n int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM schedule_adherence WHERE `+where).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	amend("WH1", "2001-01-01", "2001-01-31", time.Now())
	if n := count("associate_id = 'A3'"); n != 0 || sink.n != 0 {
		t.Fatalf("the amendment created %d rows and announced %d for a window of 2001", n, sink.n)
	}
	amend("WH1", "2036-01-01", "2036-01-31", time.Date(2036, 1, 5, 10, 0, 0, 0, time.UTC))
	var status string
	if err := conn.QueryRow(ctx, `SELECT status FROM schedule_adherence WHERE associate_id = 'A1'`).Scan(&status); err != nil || status != "no_show" || sink.n != 1 || count("true") != 1 {
		t.Fatalf("the row the migration created is judged: %q %v, %d events, %d rows", status, err, sink.n, count("true"))
	}
}

// Kills the mutant that drops the shared lock on the schedules around the instant: a fact's load must queue behind a
// publication in flight (a FOR UPDATE on the schedule row), so it never reads the assignments of a schedule that is half
// published. It fails fast: the load either finishes while the lock is held (the assertion) or is seen waiting on a lock in
// pg_stat_activity (polled with a deadline).
func TestAFactWaitsForAPublicationInFlight(t *testing.T) {
	ctx := context.Background()
	w := newRosterWired(t, nil)
	w.published(t)
	store := postgres.NewAdherenceStore(w.pool)
	uow := postgres.NewUnitOfWork(w.pool)
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { _ = tx.Rollback(ctx) }) }
	defer release()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM work_schedules WHERE site = 'WH1' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- uow.Do(ctx, func(ctx context.Context) error {
			_, err := store.LoadAssociate(ctx, "WH1", "EMP-1", mondayStart)
			return err
		})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case err := <-done:
			t.Fatalf("a fact's load finished (%v) while a publication held the schedule: it does not queue behind it", err)
		default:
		}
		var waiting int
		if err := w.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query ILIKE '%FOR SHARE%' AND datname = current_database()`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the fact's load neither finished nor waits on a lock after 10s")
		}
		select { // the poll interval of a signal that is read from the server, not a guess that something started
		case err := <-done:
			t.Fatalf("a fact's load finished (%v) while a publication held the schedule: it does not queue behind it", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the load did not finish after the publication released the schedule")
	}
}

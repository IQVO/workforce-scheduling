//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// A publication holds a number of locks that does not grow with the roster or with the offers it meets. lockWatcher is a pgx
// tracer that, when the statement that locks the open offers of the keys a change moved has ended, counts the locks the backend of
// that transaction holds (read from another connection, from pg_locks): everything the transaction has taken so far, which is
// what the lock table of the cluster has to carry for it.
type lockWatcher struct {
	observer *pgxpool.Pool
	max      atomic.Int64
	seen     atomic.Int64
}

type lockWatcherPid struct{}

const openOffersStatement = "FROM flex_offers WHERE state = 'OPEN'"

func (l *lockWatcher) TraceQueryStart(ctx context.Context, conn *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, openOffersStatement) {
		return context.WithValue(ctx, lockWatcherPid{}, int(conn.PgConn().PID()))
	}
	return ctx
}

func (l *lockWatcher) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	pid, ok := ctx.Value(lockWatcherPid{}).(int)
	if !ok {
		return
	}
	var held int64
	if err := l.observer.QueryRow(context.Background(), `SELECT count(*) FROM pg_locks WHERE pid = $1 AND granted`, pid).Scan(&held); err != nil {
		return
	}
	l.seen.Add(1)
	for {
		cur := l.max.Load()
		if held <= cur || l.max.CompareAndSwap(cur, held) {
			return
		}
	}
}

// publicationLockBudget is the most locks the transaction of a publication of 5,000 assignments over 500 shifts with 500 open offers
// holds when the offers are looked at, measured at 88 at the head that made it a constant (the tables and indexes it touches, the
// advisory lock of the decisions) with room for a table or an index more. A lock for each shift, associate or offer adds 500 to
// 5,000 and is far over it; no load changes the count.
const publicationLockBudget = 104

// watchedRacer is a flex racer whose pool reports to a lockWatcher.
func watchedRacer(t *testing.T) (*flexRacer, *lockWatcher) {
	t.Helper()
	dsn := pgtest.URL(t)
	observer, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(observer.Close)
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	watcher := &lockWatcher{observer: observer}
	cfg.MaxConns = postgres.MaxConns
	cfg.ConnConfig.Tracer = watcher
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return newFlexRacerOn(t, &racer{rosterWired: newRosterWiredOn(t, pool, nil)}), watcher
}

func (w *flexRacer) planAt(site, shift string, heads int, ver int64, id string) error {
	req := coverage.Requirement{
		Key: coverage.PlanKey{Site: shared.SiteCode(site), ShiftId: "SHIFT-" + shift, Path: "PICK"}, ScheduledShift: shared.ScheduledShiftId(shift), PlannedHeads: heads, Hours: 8,
		HeadsSource: coverage.SourceForecast, Version: ver,
	}
	_, err := w.record.Execute(context.Background(), id, req)
	return err
}

// bigSite stores, by SQL, a draft roster of 5,000 associates of the site over 500 shifts (ten for each), each qualified for PICK,
// plans every shift at heads, and opens a VET of one head over the first offersWanted shifts that the budget lets it, and returns
// the reference of the roster and how many offers it opened.
func (w *flexRacer) bigSite(t *testing.T, si int, site string, heads, offersLeft int) (usecases.ScheduleRef, int) {
	t.Helper()
	const shiftsPerSite, perShift = 500, 10
	ctx := context.Background()
	ref := usecases.ScheduleRef{Site: site, From: "2026-12-21", To: "2027-01-17"}
	if _, err := w.schedules.OpenSchedule(ctx, ref); err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		what, sql string
		args      []any
	}{
		{"shifts", `INSERT INTO scheduled_shifts (id, site, shift_date, code, start_at, end_at, start_offset_seconds, end_offset_seconds, breaks, status, cancel_reason, pattern_version, version, created_at, updated_at)
			SELECT ('0194f3c2-7b1a-7c3e-8a5d-' || lpad(to_hex($2 * 100000 + g), 12, '0'))::uuid, $1, DATE '2026-12-28', 'S' || g, TIMESTAMPTZ '2026-12-28 08:00:00+00', TIMESTAMPTZ '2026-12-28 16:00:00+00', 0, 0, '[]'::jsonb, 'SCHEDULED', '', 0, 1, now(), now()
			FROM generate_series(1, $3) g`, []any{site, si, shiftsPerSite}},
		{"profiles", `INSERT INTO work_profiles (associate_id, home_site, employment, contracted_weekly_minutes, engagement_ends_on, registered_at, updated_at, version)
			SELECT $1 || '-' || lpad(g::text, 5, '0'), $1, 'EMPLOYEE', 2400, NULL, now(), now(), 1 FROM generate_series(1, $2) g`, []any{site, shiftsPerSite * perShift}},
		{"qualifications", `INSERT INTO work_profile_qualifications (associate_id, name, valid_from, valid_until) SELECT associate_id, 'PICK', DATE '2026-01-01', NULL FROM work_profiles WHERE home_site = $1`, []any{site}},
		{"assignments", `WITH sh AS (SELECT id, shift_date, start_at, end_at, row_number() OVER (ORDER BY code) AS n FROM scheduled_shifts WHERE site = $1)
			INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, intended_path, shift_date, shift_start, shift_end)
			SELECT $1, $2::date, $3::date, $1 || '-' || lpad(g::text, 5, '0'), sh.id, 'PICK', sh.shift_date, sh.start_at, sh.end_at FROM generate_series(1, $4) g JOIN sh ON sh.n = ((g - 1) % $5) + 1`,
			[]any{site, ref.From, ref.To, shiftsPerSite * perShift, shiftsPerSite}},
	} {
		if _, err := w.pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("seed the %s of %s: %v", q.what, site, err)
		}
	}
	rows, err := w.pool.Query(ctx, `SELECT id::text FROM scheduled_shifts WHERE site = $1 ORDER BY code`, site)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	opened := 0
	for i, id := range ids {
		if err := w.planAt(site, id, heads, int64(i+1), fmt.Sprintf("big-%s-%d", site, i)); err != nil {
			t.Fatal(err)
		}
		if i%3 == 0 && opened < offersLeft {
			cmd := usecases.OpenFlexOfferCmd{Site: site, ScheduledShiftId: id, Path: "PICK", Kind: "VET", Heads: 1, OpensAt: now.Format(time.RFC3339), ClosesAt: now.Add(24 * time.Hour).Format(time.RFC3339), Reason: "UNDERSTAFFED"}
			if _, err := w.flex.OpenFlexOffer(ctx, cmd); err != nil {
				t.Fatalf("offer %s %d: %v", site, i, err)
			}
			opened++
		}
	}
	return ref, opened
}

// Three rosters of 5,000 assignments over 500 shifts, with 500 open offers among them, are published at once on a Postgres with the
// defaults of the production image (64 locks per transaction and 100 connections, a lock table of 6,400 slots the whole cluster
// shares). All three succeed (no 53200, "out of shared memory"); the transaction of each holds a number of locks that does not
// grow with the shifts, the associates or the offers; and the offers are left open by the plan that keeps their gap and closed by
// the one that drops it, in the unit of work of the publication.
func TestThreePublicationsOf5000AssignmentsWith500OpenOffersFitTheLockTable(t *testing.T) {
	for name, tc := range map[string]struct {
		heads, wantOpen, wantClosed int
	}{
		"the plan that keeps the gap leaves every offer open": {heads: 12, wantOpen: 500, wantClosed: 0},
		"the plan that closes the gap closes every offer":     {heads: 10, wantOpen: 0, wantClosed: 500},
	} {
		t.Run(name, func(t *testing.T) {
			w, watcher := watchedRacer(t)
			sites := []string{"WH1", "WH2", "WH3"}
			refs, left := make([]usecases.ScheduleRef, len(sites)), 500
			for si, site := range sites {
				var n int
				refs[si], n = w.bigSite(t, si, site, tc.heads, left)
				left -= n
			}
			w.assertProductionLockDefaults(t)
			for i, err := range w.publishAtOnce(refs) {
				if err != nil {
					t.Errorf("publication of %s: %v (an error 53200 is the lock table out of slots)", sites[i], err)
				}
			}
			var open, closed int
			if err := w.pool.QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE state = 'OPEN'), count(*) FILTER (WHERE state = 'CLOSED') FROM flex_offers`).Scan(&open, &closed); err != nil {
				t.Fatal(err)
			}
			if open != tc.wantOpen || closed != tc.wantClosed {
				t.Errorf("%d offers open and %d closed after the publications, want %d and %d", open, closed, tc.wantOpen, tc.wantClosed)
			}
			watcher.assertWithinBudget(t, len(refs))
		})
	}
}

// assertProductionLockDefaults fails unless the database runs on the defaults of the production image.
func (w *flexRacer) assertProductionLockDefaults(t *testing.T) {
	t.Helper()
	var locks, conns int
	if err := w.pool.QueryRow(context.Background(), `SELECT current_setting('max_locks_per_transaction')::int, current_setting('max_connections')::int`).Scan(&locks, &conns); err != nil || locks != 64 || conns != 100 {
		t.Fatalf("max_locks_per_transaction = %d and max_connections = %d (%v): the test runs on the defaults of the production image, 64 and 100", locks, conns, err)
	}
}

// publishAtOnce publishes every roster at the same instant and returns what each publication answered.
func (w *flexRacer) publishAtOnce(refs []usecases.ScheduleRef) []error {
	errs := make([]error, len(refs))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range refs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = w.sched.PublishSchedule(context.Background(), refs[i])
		}()
	}
	close(start)
	wg.Wait()
	return errs
}

// assertWithinBudget fails unless the statement of the open offers was watched at least once for each publication and no
// publication held more locks than the budget when it ran.
func (l *lockWatcher) assertWithinBudget(t *testing.T, publications int) {
	t.Helper()
	if n := l.seen.Load(); n < int64(publications) {
		t.Fatalf("the lock statement of the offers was watched %d times, want one for each publication at least: the test looks at nothing", n)
	}
	if held := l.max.Load(); held > publicationLockBudget {
		t.Errorf("a publication held %d locks when it looked at the open offers, want at most %d: a lock for each shift, associate or offer is what the lock table cannot carry", held, publicationLockBudget)
	} else {
		t.Logf("the most locks a publication held when it looked at the open offers: %d (budget %d)", held, publicationLockBudget)
	}
}

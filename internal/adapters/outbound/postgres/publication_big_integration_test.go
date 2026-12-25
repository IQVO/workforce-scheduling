//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// bigRosterSize is the most assignments a roster holds (ErrTooManyAssignments).
const bigRosterSize = 5000

// bigPublication stores, by SQL, a draft roster of bigRosterSize distinct associates of the site on one shift, each with a
// profile whose home is the site, and returns its reference. The use cases would take as many requests.
func (w *rosterWired) bigPublication(t *testing.T, site string) usecases.ScheduleRef {
	t.Helper()
	ctx := context.Background()
	ref := usecases.ScheduleRef{Site: site, From: "2026-12-21", To: "2027-01-17"}
	shift, err := w.svc.DeclareShift(ctx, usecases.DeclareShiftCmd{Site: site, Code: "BIG", Date: "2026-12-28", Window: usecases.WindowInput{Start: "2026-12-28T08:00:00Z", End: "2026-12-28T16:00:00Z"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.schedules.OpenSchedule(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(ctx, `INSERT INTO work_profiles (associate_id, home_site, employment, contracted_weekly_minutes, engagement_ends_on, registered_at, updated_at, version)
		SELECT $1 || '-' || lpad(g::text, 5, '0'), $1, 'EMPLOYEE', 2400, NULL, now(), now(), 1 FROM generate_series(1, $2) g`, site, bigRosterSize); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(ctx, `INSERT INTO work_schedule_assignments (site, from_date, to_date, associate_id, scheduled_shift_id, intended_path, shift_date, shift_start, shift_end)
		SELECT $1, $2::date, $3::date, $1 || '-' || lpad(g::text, 5, '0'), s.id, '', s.shift_date, s.start_at, s.end_at
		FROM scheduled_shifts s, generate_series(1, $5) g WHERE s.id = $4::uuid`, site, ref.From, ref.To, shift.Id, bigRosterSize); err != nil {
		t.Fatal(err)
	}
	return ref
}

// Three publications of rosters of 5000 distinct associates run at once on a Postgres with the defaults of the production
// image (64 locks per transaction, 100 connections: a lock table of 6400 slots shared by every service of the cluster). A
// publication that held a lock for each associate would need 15000 and the cluster would answer "out of shared memory"
// (SQLSTATE 53200) to all but two; it takes a constant number, so all three succeed.
func TestThreePublicationsOfFiveThousandDistinctAssociatesFitTheLockTable(t *testing.T) {
	w := newRosterWired(t, nil)
	sites := []string{"WH1", "WH2", "WH3"}
	refs := make([]usecases.ScheduleRef, len(sites))
	for i, s := range sites {
		refs[i] = w.bigPublication(t, s)
	}
	errs := make([]error, len(refs))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range refs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = w.schedules.PublishSchedule(context.Background(), refs[i])
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("publication of %s: %v", sites[i], err)
		}
	}
	for _, s := range sites {
		var published, assignments int
		if err := w.pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM work_schedules WHERE site = $1 AND status = 'PUBLISHED'), (SELECT count(*) FROM work_schedule_assignments WHERE site = $1)`, s).Scan(&published, &assignments); err != nil {
			t.Fatal(err)
		}
		if published != 1 || assignments != bigRosterSize {
			t.Errorf("%s: %d published schedules and %d assignments, want 1 and %d", s, published, assignments, bigRosterSize)
		}
	}
	var locks, conns int
	if err := w.pool.QueryRow(context.Background(), `SELECT current_setting('max_locks_per_transaction')::int, current_setting('max_connections')::int`).Scan(&locks, &conns); err != nil || locks != 64 || conns != 100 {
		t.Fatalf("max_locks_per_transaction = %d and max_connections = %d (%v): the test runs on the defaults of the production image, 64 and 100", locks, conns, err)
	}
}

// statementCounter counts every statement a connection sends: a query, each query of a batch and a copy.
type statementCounter struct{ n atomic.Int64 }

func (c *statementCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.n.Add(1)
	return ctx
}
func (c *statementCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (c *statementCounter) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}
func (c *statementCounter) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {
	c.n.Add(1)
}
func (c *statementCounter) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}
func (c *statementCounter) TraceCopyFromStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceCopyFromStartData) context.Context {
	c.n.Add(1)
	return ctx
}
func (c *statementCounter) TraceCopyFromEnd(context.Context, *pgx.Conn, pgx.TraceCopyFromEndData) {}

// countingPool is a pool on a fresh database like postgres.NewPool makes, whose connections count their statements.
func countingPool(t *testing.T) (*pgxpool.Pool, *statementCounter) {
	t.Helper()
	config, err := pgxpool.ParseConfig(pgtest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	counter := &statementCounter{}
	config.MaxConns = postgres.MaxConns
	config.ConnConfig.Tracer = counter
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, counter
}

// publicationStatements is the number of statements a publication of a roster of 5000 distinct associates sends, measured at
// the head that made the publication take a constant number of locks: about twenty statements of the use case (the schedule,
// the shifts, the profiles, the policy, the bookings, the time off, the lock, the batched writes of the roster, the coverage
// and the adherence) and one insert of the outbox for each of the 5001 events (ADR 0013: one row per event). The slack is what
// a later change may add before this fails: a statement for each assignment or for each associate adds 5000, and no load
// changes the count, where a bound on the wall time of the same publication fails on a busy machine.
const (
	publicationStatements     = 5022
	publicationStatementSlack = 10
)

func TestPublishingFiveThousandAssignmentsSendsAFixedNumberOfStatements(t *testing.T) {
	pool, counter := countingPool(t)
	w := newRosterWiredOn(t, pool, nil)
	ref := w.bigPublication(t, "WH1")
	counter.n.Store(0)
	if _, err := w.schedules.PublishSchedule(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	got := counter.n.Load()
	t.Logf("publishing %d assignments sent %d statements", bigRosterSize, got)
	if want := int64(publicationStatements + publicationStatementSlack); got > want {
		t.Fatalf("publishing %d assignments sent %d statements, more than the %d + %d of the head: a statement for each assignment or each associate?", bigRosterSize, got, publicationStatements, publicationStatementSlack)
	}
	if got < 5 {
		t.Fatalf("the counter saw %d statements: it is not counting", got)
	}
}

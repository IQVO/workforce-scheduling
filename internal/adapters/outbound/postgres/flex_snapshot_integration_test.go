//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// afterTap is a pgx tracer that runs a function once, when a statement that holds the text has ended: the moment between two
// statements of a read, which a test cannot otherwise hit.
type afterTap struct {
	mu    sync.Mutex
	text  string
	do    func()
	fired int
}

func (a *afterTap) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, afterKey{}, d.SQL)
}

type afterKey struct{}

func (a *afterTap) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	sql, _ := ctx.Value(afterKey{}).(string)
	a.mu.Lock()
	run := a.fired == 0 && strings.Contains(sql, a.text)
	if run {
		a.fired++
	}
	a.mu.Unlock()
	if run {
		a.do()
	}
}

// An offer is read as one: the row and its heads come from one snapshot. A head accepted and committed between the statements
// of a read made the offer torn (the row said 0 heads and one was held) and the aggregate refused to restore it.
func TestAnOfferIsReadInOneSnapshotWhateverCommitsWhileItIsRead(t *testing.T) {
	dsn, plain := openOfferDatabase(t)
	ctx := context.Background()
	if _, err := plain.Exec(ctx, `INSERT INTO flex_offers (id, site, scheduled_shift_id, path_id, kind, heads_offered, heads_accepted, opens_at, closes_at, reason_code, state, version, opened_at, updated_at)
		VALUES ($1::uuid, 'WH1', '0194f3c2-7b1a-7c3e-8a5d-000000000010', 'PICK', 'VET', 3, 0, timestamptz '2027-01-01', timestamptz '2027-01-02', 'UNDERSTAFFED', 'OPEN', 1, timestamptz '2026-12-01', timestamptz '2026-12-01')`, flexSnapshotId); err != nil {
		t.Fatal(err)
	}
	tap := &afterTap{text: "FROM flex_offers", do: func() {
		// a head accepted and committed, in a session of its own, as the statement that read the row has just ended
		if _, err := plain.Exec(ctx, `WITH u AS (UPDATE flex_offers SET heads_accepted = 1, version = 2, updated_at = timestamptz '2026-12-02' WHERE id = $1::uuid RETURNING id)
			INSERT INTO flex_offer_acceptances (flex_offer_id, associate_id, accepted_at, position) SELECT id, 'TORN-1', timestamptz '2026-12-02', 1 FROM u`, flexSnapshotId); err != nil {
			t.Errorf("the head committed between the statements: %v", err)
		}
	}}
	traced := tracedPool(t, dsn, tap)
	o, err := postgres.NewFlexOfferRepo(traced).Get(ctx, flex.Id(flexSnapshotId))
	if err != nil {
		t.Fatalf("the offer read while a head committed: %v", err)
	}
	if tap.fired != 1 {
		t.Fatalf("the head was committed %d times between the statements: the test did not engage", tap.fired)
	}
	if o.HeadsAccepted() != len(o.Acceptances()) {
		t.Fatalf("a torn offer: %d heads counted, %d held", o.HeadsAccepted(), len(o.Acceptances()))
	}
	again, err := postgres.NewFlexOfferRepo(plain).Get(ctx, flex.Id(flexSnapshotId))
	if err != nil || again.HeadsAccepted() != 1 || len(again.Acceptances()) != 1 || again.Version() != 2 {
		t.Fatalf("the offer after the commit: %v, %v", again, err)
	}
}

const flexSnapshotId = "0194f3c2-7b1a-7c3e-8a5f-0000000000aa"

// openOfferDatabase is a migrated database with a plain pool.
func openOfferDatabase(t *testing.T) (string, *pgxpool.Pool) {
	t.Helper()
	dsn := pgtest.EmptyURL(t)
	if err := postgres.RunMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	plain, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(plain.Close)
	return dsn, plain
}

func tracedPool(t *testing.T, dsn string, tracer pgx.QueryTracer) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Tracer = tracer
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// The offers a unit of work locks are read after the lock, so a writer cannot commit a head between the statements: the one that
// tries waits for the row (and here gives up after a moment, which is what the test looks for).
func TestAWriterCannotCommitAHeadBetweenTheLockOfAnOfferAndItsHeads(t *testing.T) {
	dsn, plain := openOfferDatabase(t)
	ctx := context.Background()
	if _, err := plain.Exec(ctx, `INSERT INTO flex_offers (id, site, scheduled_shift_id, path_id, kind, heads_offered, heads_accepted, opens_at, closes_at, reason_code, state, version, opened_at, updated_at)
		VALUES ($1::uuid, 'WH1', '0194f3c2-7b1a-7c3e-8a5d-000000000010', 'PICK', 'VET', 3, 0, timestamptz '2027-01-01', timestamptz '2027-01-02', 'UNDERSTAFFED', 'OPEN', 1, timestamptz '2026-12-01', timestamptz '2026-12-01')`, flexSnapshotId); err != nil {
		t.Fatal(err)
	}
	var writerErr error
	tap := &afterTap{text: "FOR UPDATE", do: func() {
		tx, err := plain.Begin(ctx)
		if err != nil {
			writerErr = err
			return
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '300ms'`); err != nil {
			writerErr = err
			return
		}
		_, writerErr = tx.Exec(ctx, `UPDATE flex_offers SET heads_accepted = 1, version = 2, updated_at = timestamptz '2026-12-02' WHERE id = $1::uuid`, flexSnapshotId)
	}}
	traced := tracedPool(t, dsn, tap)
	repo, uow := postgres.NewFlexOfferRepo(traced), postgres.NewUnitOfWork(traced)
	var held *flex.Offer
	if err := uow.Do(ctx, func(ctx context.Context) error {
		var err error
		held, err = repo.GetForUpdate(ctx, flex.Id(flexSnapshotId))
		return err
	}); err != nil {
		t.Fatalf("the offer read under its lock: %v", err)
	}
	if tap.fired != 1 {
		t.Fatalf("the writer ran %d times: the test did not engage", tap.fired)
	}
	var pgErr *pgconn.PgError
	if !errors.As(writerErr, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("a writer between the lock and the read = %v, want it to wait for the row (lock_not_available)", writerErr)
	}
	if held.HeadsAccepted() != 0 || len(held.Acceptances()) != 0 {
		t.Fatalf("the offer held: %d heads counted, %d held", held.HeadsAccepted(), len(held.Acceptances()))
	}
}

// The offers a unit of work locks come with their heads in the order they were taken, not in the order of the associates' ids.
func TestTheOpenOffersAreLockedWithTheirHeadsInTheOrderTheyWereTaken(t *testing.T) {
	dsn, plain := openOfferDatabase(t)
	ctx := context.Background()
	const shift = "0194f3c2-7b1a-7c3e-8a5d-000000000010"
	if _, err := plain.Exec(ctx, `INSERT INTO flex_offers (id, site, scheduled_shift_id, path_id, kind, heads_offered, heads_accepted, opens_at, closes_at, reason_code, state, version, opened_at, updated_at)
		VALUES ($1::uuid, 'WH1', $2::uuid, 'PICK', 'VET', 3, 2, timestamptz '2027-01-01', timestamptz '2027-01-02', 'UNDERSTAFFED', 'OPEN', 3, timestamptz '2026-12-01', timestamptz '2026-12-03')`, flexSnapshotId, shift); err != nil {
		t.Fatal(err)
	}
	if _, err := plain.Exec(ctx, `INSERT INTO flex_offer_acceptances (flex_offer_id, associate_id, accepted_at, position) VALUES
		($1::uuid, 'ZED', timestamptz '2026-12-02', 1), ($1::uuid, 'ABE', timestamptz '2026-12-03', 2)`, flexSnapshotId); err != nil {
		t.Fatal(err)
	}
	pool := tracedPool(t, dsn, nil)
	repo, uow := postgres.NewFlexOfferRepo(pool), postgres.NewUnitOfWork(pool)
	var locked []*flex.Offer
	if err := uow.Do(ctx, func(ctx context.Context) error {
		var err error
		locked, err = repo.LockOpen(ctx, []flex.Key{{Shift: shift, Path: "PICK"}})
		return err
	}); err != nil {
		t.Fatalf("the offer locked with its heads: %v", err)
	}
	if len(locked) != 1 || len(locked[0].Acceptances()) != 2 || locked[0].Acceptances()[0].Associate != "ZED" || locked[0].Acceptances()[1].Associate != "ABE" {
		t.Fatalf("locked = %v", locked)
	}
}

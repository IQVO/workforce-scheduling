//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// An opening that has read the shift before it was cancelled and waits for the coverage row must not commit an OPEN offer on the
// cancelled shift: the opening takes the shift row in SHARE mode first, the cancellation holds it exclusively, so one of the two
// goes first and the other sees what it did.
func TestAnOpeningRacingACancellationNeverLeavesAnOpenOfferOnACancelledShift(t *testing.T) {
	w := newFlexRacer(t)
	ctx := context.Background()
	_, shift := w.world(t)
	holder, holderPid := w.holdCoverageRow(t, shift)
	defer func() { _ = holder.Rollback(ctx) }()
	opened := make(chan error, 1)
	go func() { _, err := w.offer(shift, "VET", 2); opened <- err }()
	w.waitForAnyWaiter(t, holderPid)
	cancelled := make(chan error, 1)
	go func() { _, err := w.calendar.CancelShift(ctx, shift, "WEATHER"); cancelled <- err }()
	// either the cancellation commits at once (nothing of the opening is in its way) or it waits for the shift row the opening
	// holds in SHARE mode; the holder lets go in both cases, and the opening and the cancellation take their turns
	cancelErr, done := w.waitForTheCancellationOrItsWait(ctx, cancelled, holderPid)
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	openErr := <-opened
	if !done {
		cancelErr = <-cancelled
	}
	if cancelErr != nil {
		t.Fatalf("cancel: %v", cancelErr)
	}
	w.assertNoOpenOfferOnTheCancelledShift(t, shift, openErr)
}

// holdCoverageRow locks the coverage row of the shift and PICK in a transaction of its own; the holder's pid comes with it.
func (w *flexRacer) holdCoverageRow(t *testing.T, shift string) (pgx.Tx, int) {
	t.Helper()
	ctx := context.Background()
	holder, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := holder.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(ctx, `SELECT 1 FROM coverage WHERE scheduled_shift_id = $1::uuid AND path_id = 'PICK' FOR UPDATE`, shift); err != nil {
		t.Fatal(err)
	}
	return holder, pid
}

// waitForTheCancellationOrItsWait returns when the cancellation has answered (done) or waits for a lock on the shifts.
func (w *flexRacer) waitForTheCancellationOrItsWait(ctx context.Context, cancelled chan error, holderPid int) (err error, done bool) {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err = <-cancelled:
			return err, true
		case <-time.After(20 * time.Millisecond):
		}
		if w.hasWaiterOn(ctx, "scheduled_shifts", holderPid) {
			return nil, false
		}
	}
	return nil, false
}

// assertNoOpenOfferOnTheCancelledShift fails the test when an offer is OPEN on the shift that is CANCELLED, and holds the answer of
// the opening to the two ways it may end: refused as a cancelled shift, or committed and closed by the cancellation.
func (w *flexRacer) assertNoOpenOfferOnTheCancelledShift(t *testing.T, shift string, openErr error) {
	t.Helper()
	var state, status string
	if err := w.pool.QueryRow(context.Background(), `SELECT coalesce(o.state, 'NONE'), s.status FROM scheduled_shifts s LEFT JOIN flex_offers o ON o.scheduled_shift_id = s.id WHERE s.id = $1::uuid`, shift).Scan(&state, &status); err != nil {
		t.Fatal(err)
	}
	if status != "CANCELLED" || state == "OPEN" {
		t.Fatalf("the offer is %s on a shift that is %s (the opening answered %v)", state, status, openErr)
	}
	if openErr != nil && !errors.Is(openErr, flex.ErrShiftCancelled) {
		t.Fatalf("an opening that lost the race answered %v, want %v or success followed by the closing", openErr, flex.ErrShiftCancelled)
	}
	if openErr == nil && state != "CLOSED" {
		t.Fatalf("an opening that committed before the cancellation left the offer %s, want CLOSED", state)
	}
}

// hasWaiterOn reports whether a session other than the holder waits on a lock in a statement that names the table.
func (w *flexRacer) hasWaiterOn(ctx context.Context, table string, holderPid int) bool {
	var waiter int
	err := w.pool.QueryRow(ctx, `SELECT pid FROM pg_stat_activity WHERE datname = current_database() AND pid <> $1 AND wait_event_type = 'Lock' AND query ILIKE '%' || $2 || '%' LIMIT 1`, holderPid, table).Scan(&waiter)
	return err == nil
}

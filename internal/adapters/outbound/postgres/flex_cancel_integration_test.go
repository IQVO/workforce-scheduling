//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// An opening that has read the shift before it was cancelled and waits for the coverage row must not commit an OPEN offer on the
// cancelled shift: the opening takes the shift row in SHARE mode first, the cancellation holds it exclusively, so one of the two
// goes first and the other sees what it did.
func TestAnOpeningRacingACancellationNeverLeavesAnOpenOfferOnACancelledShift(t *testing.T) {
	w := newFlexRacer(t)
	ctx := context.Background()
	_, shift := w.world(t)
	holder, err := w.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	var holderPid int
	if err := holder.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holderPid); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(ctx, `SELECT 1 FROM coverage WHERE scheduled_shift_id = $1::uuid AND path_id = 'PICK' FOR UPDATE`, shift); err != nil {
		t.Fatal(err)
	}
	opened := make(chan error, 1)
	go func() { _, err := w.offer(shift, "VET", 2); opened <- err }()
	// the opening waits for the coverage row, or (with the shift row taken first) it already holds the shift in SHARE mode and the
	// cancellation waits for it: either way somebody waits on a lock of a row the holder or the opening has
	cancelled := make(chan error, 1)
	w.waitForAnyWaiter(t, holderPid)
	var cancelErr error
	cancelDone := false
	go func() { _, err := w.calendar.CancelShift(ctx, shift, "WEATHER"); cancelled <- err }()
	// either the cancellation commits at once (nothing of the opening is in its way) or it waits for the shift row the opening
	// holds in SHARE mode; the holder lets go in both cases, and the opening and the cancellation take their turns
	deadline := time.Now().Add(30 * time.Second)
	for !cancelDone && !w.hasWaiterOn(ctx, "scheduled_shifts", holderPid) && time.Now().Before(deadline) {
		select {
		case cancelErr = <-cancelled:
			cancelDone = true
		case <-time.After(20 * time.Millisecond):
		}
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	openErr := <-opened
	if !cancelDone {
		cancelErr = <-cancelled
	}
	if cancelErr != nil {
		t.Fatalf("cancel: %v", cancelErr)
	}
	var state, status string
	if err := w.pool.QueryRow(ctx, `SELECT coalesce(o.state, 'NONE'), s.status FROM scheduled_shifts s LEFT JOIN flex_offers o ON o.scheduled_shift_id = s.id WHERE s.id = $1::uuid`, shift).Scan(&state, &status); err != nil {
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

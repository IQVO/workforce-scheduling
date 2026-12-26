//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"testing"
	"time"
)

// The same associate asks twice at once. Both requests have read the offer (no head yet) and wait for the
// row of the schedule; the second must find the head of the first after the lock and answer the replay, never a second head and never
// the roster's already-assigned.
func TestTheAssociateAskingTwiceAtOnceIsOneHeadAndOneReplay(t *testing.T) {
	w := newFlexRacer(t)
	ctx := context.Background()
	_, shift := w.world(t)
	w.qualified(t, "TWICE")
	id, err := w.offer(shift, "VET", 3)
	if err != nil {
		t.Fatal(err)
	}
	holderPid, release := w.holdScheduleRow(t)
	defer release()
	var wg sync.WaitGroup
	codes := make([]string, 2)
	replayed := make([]bool, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := w.flex.AcceptFlexOffer(ctx, id, "TWICE")
			if err != nil {
				codes[i] = err.Error()
				return
			}
			replayed[i] = v.Replayed
		}()
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		var waiting int
		_ = w.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> $1 AND wait_event_type = 'Lock'`, holderPid).Scan(&waiting)
		if waiting >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the two acceptances never waited for the row of the schedule")
		}
		time.Sleep(20 * time.Millisecond) // polling the activity table for the waiters
	}
	release()
	wg.Wait()
	n := 0
	for i := range 2 {
		if replayed[i] {
			n++
		}
		if codes[i] != "" {
			t.Errorf("acceptance %d of the same associate failed: %s", i, codes[i])
		}
	}
	if n != 1 {
		t.Errorf("replays = %d, want exactly 1 of the 2 requests", n)
	}
	if _, _, _, taken, _, _ := w.storedOffer(t, id); taken != 1 {
		t.Errorf("heads taken = %d, want 1", taken)
	}
}

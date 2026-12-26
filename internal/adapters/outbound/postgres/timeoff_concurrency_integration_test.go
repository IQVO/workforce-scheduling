//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// requestAt asks for time off of the associate for the whole day, in Lisbon (UTC in December).
func (w *racer) requestAt(t *testing.T, who, date string) string {
	t.Helper()
	v, err := w.timeOff.RequestTimeOff(context.Background(), usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: who, Reason: "ANNUAL_LEAVE", Zone: "Europe/Lisbon", FromDate: date, ToDate: date})
	if err != nil {
		t.Fatal(err)
	}
	return v.Id
}

// An approval and an assignment of the same associate over the same hours race: 4 approvals (of 4 requests for the day) and
// 4 assignments of the shift of that day, released together, 200 rounds, on a published schedule. The two take the lock of the
// associate before they read the facts, so they happen in one order only: either the assignments hold (and every approval is
// refused, naming the assignment) or an approval holds (and every assignment is refused as inside time off); never both, never
// a deadlock (40P01 would surface as another error), and after every round no approved request overlaps a live assignment,
// which a brute force over what is stored checks.
func TestAnApprovalAndAnAssignmentOfTheSameAssociateNeverBothSucceed(t *testing.T) {
	w := newRacer(t)
	ref := refOf("2026-12-21", "2027-01-17")
	w.profile(t, "ANCHOR")
	w.profile(t, "H")
	w.open(t, ref)
	day := w.shift(t, "2026-12-28", "2026-12-28T08:00:00Z", "2026-12-28T16:00:00Z")
	anchor := w.shift(t, "2026-12-29", "2026-12-29T08:00:00Z", "2026-12-29T16:00:00Z")
	if err := w.assign(ref, "ANCHOR", anchor); err != nil { // an amendment needs a published schedule, and a publication an assignment
		t.Fatal(err)
	}
	if _, err := w.schedules.PublishSchedule(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	const actors, rounds = 8, 200
	var assignedFirst, approvedFirst int
	for round := range rounds {
		ids := make([]string, actors/2)
		for i := range ids {
			ids[i] = w.requestAt(t, "H", "2026-12-28")
		}
		assigned, approved := w.race(t, round, ref, day, ids)
		if t.Failed() {
			return
		}
		w.oracle(t, round, ref, day, ids)
		if assigned > 0 {
			assignedFirst++
			if err := w.unassign(ref, "H", day); err != nil {
				t.Fatal(err)
			}
		} else if approved > 0 {
			approvedFirst++
		}
		for _, id := range ids { // free the window for the next round: cancel what was approved, and what was not
			if _, err := w.timeOff.CancelTimeOff(context.Background(), id); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Logf("%d rounds: the assignment came first in %d, an approval in %d", rounds, assignedFirst, approvedFirst)
}

// race releases together the assignments of the shift (the even actors) and the approvals of the requests (the odd ones) and
// returns how many of each succeeded; any outcome that is not success or the one refusal of its kind fails the test, and so
// does a round where both kinds succeeded or none did.
func (w *racer) race(t *testing.T, round int, ref usecases.ScheduleRef, shift string, ids []string) (assigned, approved int) {
	t.Helper()
	var mu sync.Mutex
	fanOut(len(ids)*2, func(i int) {
		var err error
		okKind, refusals := &assigned, []error{schedule.ErrAssignmentInsideTimeOff, schedule.ErrAlreadyAssigned}
		if i%2 == 0 {
			err = w.assign(ref, "H", shift)
		} else {
			_, err = w.timeOff.ApproveTimeOff(context.Background(), ids[i/2])
			okKind, refusals = &approved, []error{timeoff.ErrOverlapsSchedule}
		}
		mu.Lock()
		defer mu.Unlock()
		if err == nil {
			*okKind++
		} else if !slices.ContainsFunc(refusals, func(target error) bool { return errors.Is(err, target) }) {
			t.Errorf("round %d: actor %d = %v", round, i, err)
		}
	})
	if assigned > 1 || (assigned > 0 && approved > 0) {
		t.Fatalf("round %d: %d assignments and %d approvals succeeded: both outcomes happened", round, assigned, approved)
	}
	if assigned == 0 && approved == 0 && !t.Failed() {
		t.Fatalf("round %d: nothing succeeded: an approval and an assignment of a free associate refused each other", round)
	}
	return assigned, approved
}

// oracle is the brute force: it reads everything stored and fails when an approved request of H overlaps the shift of an
// assignment of H in the published schedule.
func (w *racer) oracle(t *testing.T, round int, ref usecases.ScheduleRef, shift string, ids []string) {
	t.Helper()
	ctx := context.Background()
	sc, err := w.schedules.GetSchedule(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	holds := false
	for _, a := range sc.Assignments {
		holds = holds || (a.AssociateId == "H" && a.ScheduledShiftId == shift)
	}
	for _, id := range ids {
		v, err := w.timeOff.GetTimeOff(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if v.State == "APPROVED" && holds { // every request of the round is for the day of the shift
			t.Fatalf("round %d: request %s is approved over a live assignment of the associate", round, id)
		}
	}
	page, err := w.timeOff.ListTimeOff(ctx, usecases.TimeOffQuery{AssociateId: "H", State: "APPROVED", Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if holds && len(page.Items) > 0 {
		t.Fatalf("round %d: %d approved requests stand over a live assignment", round, len(page.Items))
	}
}

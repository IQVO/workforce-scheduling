//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// Two schedules of two adjacent periods, one associate, two overlapping shifts at the seam: exactly one assignment wins
// and the other is the double booking, whichever request is served first.
func TestTwoSchedulesNeverBookOneAssociateOnOverlappingShifts(t *testing.T) {
	w := newRacer(t)
	a, b := refOf("2026-12-21", "2026-12-27"), refOf("2026-12-28", "2027-01-03")
	w.open(t, a)
	w.open(t, b)
	for round := range 20 {
		who := fmt.Sprintf("R%03d", round)
		w.profile(t, who)
		x := w.shift(t, "2026-12-27", "2026-12-27T22:00:00Z", "2026-12-28T06:00:00Z")
		y := w.shift(t, "2026-12-28", "2026-12-28T02:00:00Z", "2026-12-28T10:00:00Z")
		errs := make([]error, 2)
		fanOut(2, func(i int) {
			if i == 0 {
				errs[0] = w.assign(a, who, x)
			} else {
				errs[1] = w.assign(b, who, y)
			}
		})
		won := 0
		for _, e := range errs {
			switch {
			case e == nil:
				won++
			case !errors.Is(e, schedule.ErrDoubleBooked):
				t.Fatalf("round %d: %v", round, e)
			}
		}
		if won != 1 {
			t.Fatalf("round %d: %d winners (%v)", round, won, errs)
		}
	}
}

// The use case locks the schedule row: forty assignments of different associates to one schedule all succeed, in turn,
// and each moves the version by one. Without the lock the losers of the version guard answer a conflict.
func TestParallelAssignmentsToOneScheduleAllSucceed(t *testing.T) {
	w := newRacer(t)
	r := refOf("2026-12-21", "2027-01-03")
	w.open(t, r)
	x := w.shift(t, "2026-12-28", "2026-12-28T08:00:00Z", "2026-12-28T16:00:00Z")
	const n = 40
	for i := range n {
		w.profile(t, fmt.Sprintf("P%03d", i))
	}
	errs := make([]error, n)
	fanOut(n, func(i int) { errs[i] = w.assign(r, fmt.Sprintf("P%03d", i), x) })
	for i, e := range errs {
		if e != nil {
			t.Fatalf("assignment %d: %v", i, e)
		}
	}
	got, err := w.schedules.GetSchedule(context.Background(), r)
	if err != nil || got.Version != n+1 || got.AssignmentCount != n {
		t.Fatalf("schedule = version %d, %d assignments, %v; want %d and %d", got.Version, got.AssignmentCount, err, n+1, n)
	}
}

// A publication and an assignment race: whichever is served first, the events of the schedule are the publication, once,
// and one AssociateScheduled for each stored row. Without the row lock the later one loses what the earlier one wrote.
func TestAnAssignmentRacingAPublicationIsNeverLostFromTheEvents(t *testing.T) {
	w := newRacer(t)
	for round := range 15 {
		from := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC).AddDate(0, 0, round*3)
		r := refOf(from.Format("2006-01-02"), from.AddDate(0, 0, 2).Format("2006-01-02"))
		w.open(t, r)
		d := from.Format("2006-01-02")
		x := w.shift(t, d, d+"T08:00:00Z", d+"T16:00:00Z")
		p1, p2 := fmt.Sprintf("Q%03da", round), fmt.Sprintf("Q%03db", round)
		w.profile(t, p1)
		w.profile(t, p2)
		if err := w.assign(r, p1, x); err != nil {
			t.Fatal(err)
		}
		var perr, aerr error
		fanOut(2, func(i int) {
			if i == 0 {
				_, perr = w.schedules.PublishSchedule(context.Background(), r)
			} else {
				aerr = w.assign(r, p2, x)
			}
		})
		if perr != nil || aerr != nil {
			t.Fatalf("round %d: publish %v, assign %v", round, perr, aerr)
		}
		got, err := w.schedules.GetSchedule(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		scheduled, published := w.eventsOf(t, "WH1/"+r.From+"/"+r.To)
		if got.AssignmentCount != 2 || scheduled != 2 || published != 1 || got.Status != "PUBLISHED" {
			t.Fatalf("round %d: %d assignments, %d scheduled events, %d published events, %s", round, got.AssignmentCount, scheduled, published, got.Status)
		}
	}
}

// eventsOf counts the AssociateScheduled and SchedulePublished events of the schedule whose subject starts with prefix.
func (w *racer) eventsOf(t *testing.T, prefix string) (scheduled, published int) {
	t.Helper()
	for _, m := range w.sink.messages(t) {
		if !strings.HasPrefix(string(m.Key), prefix) {
			continue
		}
		switch {
		case strings.HasSuffix(m.EventType, "AssociateScheduled"):
			scheduled++
		case strings.HasSuffix(m.EventType, "SchedulePublished"):
			published++
		}
	}
	return scheduled, published
}

// An unassignment and an assignment of the same shift race on a published schedule: each is either done or refused by the
// state the other left, and no assignment row is stored twice.
func TestAnUnassignmentRacingAnAssignmentOnlyEverSeesTheStateTheOtherLeft(t *testing.T) {
	w := newRacer(t)
	r := refOf("2026-12-21", "2027-01-03")
	w.open(t, r)
	x := w.shift(t, "2026-12-28", "2026-12-28T08:00:00Z", "2026-12-28T16:00:00Z")
	w.profile(t, "U1")
	w.profile(t, "U2")
	if err := w.assign(r, "U1", x); err != nil {
		t.Fatal(err)
	}
	if _, err := w.schedules.PublishSchedule(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	for round := range 15 {
		var e1, e2 error
		fanOut(2, func(i int) {
			if i == 0 {
				e1 = w.unassign(r, "U1", x)
			} else {
				e2 = w.assign(r, "U2", x)
			}
		})
		if e1 != nil && !errors.Is(e1, schedule.ErrNotAssigned) {
			t.Fatalf("round %d: unassign %v", round, e1)
		}
		if e2 != nil && !errors.Is(e2, schedule.ErrAlreadyAssigned) && !errors.Is(e2, schedule.ErrDoubleBooked) {
			t.Fatalf("round %d: assign %v", round, e2)
		}
		_ = w.unassign(r, "U2", x)
		if err := w.assign(r, "U1", x); err != nil {
			t.Fatalf("round %d reset: %v", round, err)
		}
	}
}

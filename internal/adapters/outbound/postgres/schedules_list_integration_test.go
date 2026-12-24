//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// A listed schedule reports the assignments of that schedule, not those of the site.
func TestTheListCountsTheAssignmentsOfEachSchedule(t *testing.T) {
	w := newRacer(t)
	a, b := refOf("2026-12-21", "2026-12-27"), refOf("2026-12-28", "2027-01-03")
	w.open(t, a)
	w.open(t, b)
	x := w.shift(t, "2026-12-22", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	y := w.shift(t, "2026-12-29", "2026-12-29T08:00:00Z", "2026-12-29T16:00:00Z")
	for _, p := range []string{"L1", "L2", "L3"} {
		w.profile(t, p)
	}
	for _, p := range []string{"L1", "L2"} {
		if err := w.assign(a, p, x); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.assign(b, "L3", y); err != nil {
		t.Fatal(err)
	}
	page, err := w.schedules.ListSchedules(context.Background(), usecases.ScheduleQuery{Site: "WH1"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, it := range page.Items {
		got[it.From] = it.AssignmentCount
	}
	if got["2026-12-21"] != 2 || got["2026-12-28"] != 1 {
		t.Fatalf("assignment counts = %v, want 2 and 1", got)
	}
}

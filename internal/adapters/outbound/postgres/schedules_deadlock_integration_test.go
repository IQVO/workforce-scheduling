//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// Many opens of overlapping periods at once: one is created per round and the others are refused as overlapping, never
// a deadlock (40P01 would surface as a server error). Without the lock on the site, the exclusion constraint of two
// uncommitted rows makes the database kill one of them.
func TestSimultaneousOpensOfOverlappingPeriodsNeverDeadlock(t *testing.T) {
	w := newRacer(t)
	var failures atomic.Int64
	for round := range 300 {
		base := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, round*40)
		fanOut(6, func(i int) {
			from, to := base.AddDate(0, 0, i).Format("2006-01-02"), base.AddDate(0, 0, i+30).Format("2006-01-02")
			if _, err := w.schedules.OpenSchedule(context.Background(), refOf(from, to)); err != nil && !errors.Is(err, schedule.ErrScheduleOverlaps) {
				failures.Add(1)
				t.Errorf("round %d: %v", round, err)
			}
		})
	}
	if failures.Load() > 0 {
		t.Fatalf("%d opens failed with something other than an overlap", failures.Load())
	}
}

type bookJob struct {
	r          usecases.ScheduleRef
	who, shift string
}

// Eight associates are assigned, in a shuffled order and all at once, to three adjacent schedules whose seams hold two
// conflicting pairs of shifts. Every request is accepted or the double booking; none is a deadlock. The order in which a
// save locks its associates is what keeps it so.
func TestAssignmentsAcrossAdjacentSchedulesNeverDeadlock(t *testing.T) {
	w := newRacer(t)
	a, b, c := refOf("2026-12-21", "2026-12-27"), refOf("2026-12-28", "2027-01-03"), refOf("2027-01-04", "2027-01-10")
	for _, r := range []usecases.ScheduleRef{a, b, c} {
		w.open(t, r)
	}
	sA := w.shift(t, "2026-12-27", "2026-12-27T22:00:00Z", "2026-12-28T06:00:00Z")
	sB := w.shift(t, "2026-12-28", "2026-12-28T02:00:00Z", "2026-12-28T10:00:00Z")
	sB2 := w.shift(t, "2027-01-03", "2027-01-03T22:00:00Z", "2027-01-04T06:00:00Z")
	sC := w.shift(t, "2027-01-04", "2027-01-04T03:00:00Z", "2027-01-04T11:00:00Z")
	people := make([]string, 8)
	for i := range people {
		people[i] = fmt.Sprintf("H%d", i)
		w.profile(t, people[i])
	}
	rng := rand.New(rand.NewSource(7))
	var mu sync.Mutex
	for round := range 30 {
		var jobs []bookJob
		for _, p := range people {
			jobs = append(jobs, bookJob{a, p, sA}, bookJob{b, p, sB}, bookJob{b, p, sB2}, bookJob{c, p, sC})
		}
		rng.Shuffle(len(jobs), func(i, j int) { jobs[i], jobs[j] = jobs[j], jobs[i] })
		done := make([]bool, len(jobs))
		fanOut(len(jobs), func(i int) {
			err := w.assign(jobs[i].r, jobs[i].who, jobs[i].shift)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				done[i] = true
			case !errors.Is(err, schedule.ErrDoubleBooked):
				t.Errorf("round %d: %v", round, err)
			}
		})
		if t.Failed() {
			return
		}
		for i, d := range done {
			if d {
				if err := w.unassign(jobs[i].r, jobs[i].who, jobs[i].shift); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

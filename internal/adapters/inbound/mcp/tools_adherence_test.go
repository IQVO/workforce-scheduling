package mcp_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

func missedOf(r *rig) (n int) {
	for _, name := range r.store.EventNames() {
		if name == "ScheduleAdherenceMissed" {
			n++
		}
	}
	return n
}

// A publication through the tool creates the adherence rows (this binary judges them as the api does): with no attendance
// collected, no amendment afterwards judges an absence however late the clock is, and on a deployment that collects the floor
// the same amendment is a no show. The tool announces nothing itself.
func TestAPublicationThroughTheToolJudgesNoAbsenceWhenTheFloorIsNotCollected(t *testing.T) {
	collecting := adherence.DefaultConfig()
	collecting.FactsCollected = true
	for name, c := range map[string]struct {
		cfg    adherence.Config
		status adherence.Status
		events int
	}{"nothing collected": {adherence.DefaultConfig(), adherence.Pending, 0}, "the floor collected": {collecting, adherence.NoShow, 1}} {
		t.Run(name, func(t *testing.T) {
			r := newRigCfg(t, c.cfg, nil)
			r.seed()
			r.assign("EMP-1042", "mon", "PICK")
			r.assign("EMP-2001", "tue", "")
			r.ok("publish_work_schedule", r.publishArgs(nil))
			if got := missedOf(r); got != 0 {
				t.Fatalf("the publication announced %d misses", got)
			}
			r.clock.Set(time.Date(2026, 12, 28, 11, 0, 0, 0, time.UTC)) // three hours into the shift of Monday
			_, err := r.schedules.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: r.ref(), AssociateId: "EMP-2001", ScheduledShiftId: r.shifts["tue"]})
			must(t, err)
			rows := r.store.AdherenceRows()
			var got adherence.Status
			for _, x := range rows {
				if x.Associate == "EMP-1042" {
					got = x.Status
				}
			}
			if got != c.status || missedOf(r) != c.events {
				t.Fatalf("EMP-1042 is %q with %d events, want %q and %d", got, missedOf(r), c.status, c.events)
			}
		})
	}
}

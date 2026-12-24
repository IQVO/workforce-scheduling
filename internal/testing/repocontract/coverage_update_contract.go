package repocontract

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
)

// More heads published than the plan requires leave a gap of zero, never a negative one, when the row already exists and
// is rewritten: the plan shrinks below the published heads.
func coverageMoreThanRequired(t *testing.T, e Env) {
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := coverage.Key{Shift: sh.Id, Path: "PICK"}
	storePlan(t, e, plan(sh.Id, "PICK", 3, 1))
	refresh(t, e, "WH1", covAt, key)
	roster(t, e, true, seat{"A1", "PICK", sh}, seat{"A2", "PICK", sh})
	refresh(t, e, "WH1", covAt.Add(time.Minute), key)
	storePlan(t, e, plan(sh.Id, "PICK", 1, 2))
	evs := refresh(t, e, "WH1", covAt.Add(2*time.Minute), key)
	got := row(t, e, key)
	if got.Required != 1 || got.Published != 2 || got.Gap != 0 || got.Version != 3 {
		t.Fatalf("two published against a plan of one: %+v, want a gap of 0 at version 3", got)
	}
	expectOneGap(t, "the plan shrinks below the roster", evs, 0, 3)
}

// The row follows the plan that decides it: the plan with the smallest key. A plan of another site than the shift
// makes the row that site's and flags it; a plan of the shift's own site with a smaller key takes the row back.
func coverageSiteFollowsThePlan(t *testing.T, e Env) {
	sh := seedShift(t, e, 1, "WH1", "S1", "2027-01-12T08:00:00Z", "2027-01-12T16:00:00Z")
	key := coverage.Key{Shift: sh.Id, Path: "PICK"}
	elsewhere := plan(sh.Id, "PICK", 4, 1)
	elsewhere.Key.Site = "WH2"
	storePlan(t, e, elsewhere)
	refresh(t, e, "WH1", covAt, key)
	if got := row(t, e, key); got.Site != "WH2" || !got.SiteMismatch || got.Required != 4 {
		t.Fatalf("the plan of another site: %+v, want the row of WH2, flagged", got)
	}
	storePlan(t, e, plan(sh.Id, "PICK", 2, 1))
	refresh(t, e, "WH1", covAt.Add(time.Minute), key)
	got := row(t, e, key)
	if got.Site != "WH1" || got.SiteMismatch || got.Required != 2 || got.Version != 2 {
		t.Fatalf("the plan of the shift's own site with the smaller key: %+v, want the row of WH1, not flagged, version 2", got)
	}
}

package http_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// Killing tests for survivors of the review mutants over the problem catalogue's replay classes.

// RETRYABLE is the class of every refusal a later request can change; the rest are FINAL. This is the
// reviewed table: a class moved in the catalogue must move here with its reason.
// changed because: the work profile adds three refusals a later request can change: a profile registered later, a
// qualification granted later, a revoke that makes room; the work rules add two: a policy defined later, and a limit
// loosened later that lets a long shift in; the work schedules add the misses and the rules an assignment or a
// publication breaks, each of which another request (a profile, a qualification, the calendar, another schedule, an
// unassignment) can lift; the time off requests add three: a request made later, an approved window cancelled later
// (assignment-inside-time-off), and published assignments removed later (time-off-overlaps-schedule); the flex offers add
// eight: an offer made later, a window that opens or an offer that ends, an open offer that ends (flex-offer-exists), a gap
// or a surplus that appears (no-coverage-gap, no-coverage-surplus) or grows (flex-heads-above-coverage), an associate who is
// scheduled later (associate-not-scheduled) and a schedule published later (flex-schedule-not-published); the schedule proposal adds
// three that no key ever holds (it is a GET) but whose answer depends on state a later request changes: a window a schedule is
// opened for, gaps that are narrowed or closed, and associates who stop being qualified.
var retryableSlugs = map[string]bool{
	"not-found": true, "concurrent-update": true, "no-change": true, "pattern-does-not-run": true,
	"profile-not-found": true, "qualification-not-held": true, "too-many-qualifications": true,
	"work-rules-not-found": true, "shift-exceeds-site-maximum": true,
	"work-schedule-not-found": true, "coverage-not-found": true, "adherence-not-found": true, "already-assigned": true, "not-assigned": true, "too-many-assignments": true, "associate-double-booked": true,
	"schedule-not-publishable": true, "no-work-profile": true, "shift-not-schedulable": true, "home-site-mismatch": true, "qualification-missing": true,
	"associate-unavailable": true, "rest-rule-broken": true, "weekly-minutes-exceeded": true, "consecutive-days-exceeded": true,
	"assignment-inside-time-off": true, "time-off-not-found": true, "time-off-overlaps-schedule": true,
	"flex-offer-not-found": true, "flex-offer-outside-window": true, "flex-offer-exists": true, "no-coverage-gap": true, "no-coverage-surplus": true,
	"flex-heads-above-coverage": true, "associate-not-scheduled": true, "flex-schedule-not-published": true,
	"proposal-window-spans-schedules": true, "proposal-too-many-gaps": true, "proposal-too-large": true,
}

func TestOnlyTheRefusalsALaterRequestCanChangeAreRetryable(t *testing.T) {
	for _, e := range inboundhttp.Catalogue() {
		want := "FINAL"
		if retryableSlugs[e.Slug] {
			want = "RETRYABLE"
		}
		if e.Class != want {
			t.Errorf("%s has class %s, want %s", e.Slug, e.Class, want)
		}
	}
}

// A shift of a day the pattern does not run on is refused 422 pattern-does-not-run; once the pattern is
// redefined to run that day, the same request under the same key must execute, not replay the refusal.
func TestPatternDoesNotRunReleasesTheKeySoTheRetryAfterARedefinitionSucceeds(t *testing.T) {
	f := newFixture(t)
	f.definePattern() // Monday..Friday
	const saturday = `{"pattern_code":"DAY","date":"2026-12-26"}`
	first := f.withKey("POST", "/sites/WH1/scheduled-shifts", saturday, "sat")
	if first.status != 422 || first.slug(t) != "pattern-does-not-run" {
		t.Fatalf("first = %d %s", first.status, first.body)
	}
	redefine := strings.Replace(strings.Replace(dayPattern, `"code":"DAY",`, "", 1), `"friday"`, `"friday","saturday"`, 1)
	if a := f.put("/sites/WH1/shift-patterns/DAY", redefine); a.status != 200 {
		t.Fatalf("redefine = %d %s", a.status, a.body)
	}
	second := f.withKey("POST", "/sites/WH1/scheduled-shifts", saturday, "sat")
	if second.status != 201 || second.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("the retry after the redefinition = %d replayed=%q %s", second.status, second.header.Get("Idempotency-Replayed"), second.body)
	}
}

// Rescheduling a shift to the window it already has is 409 no-change; once another request moved the
// shift, the same request under the same key is a change and must execute.
func TestNoChangeReleasesTheKeySoTheRetryAfterAnotherMoveSucceeds(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	id := f.scheduleOne("2026-12-21")
	cur := f.get("/scheduled-shifts/" + id).json(t)
	raw, _ := json.Marshal(map[string]any{"start": cur["start"], "end": cur["end"], "breaks": cur["breaks"]})
	same := string(raw)
	first := f.withKey("POST", "/scheduled-shifts/"+id+"/reschedules", same, "same-window")
	if first.status != 409 || first.slug(t) != "no-change" {
		t.Fatalf("first = %d %s", first.status, first.body)
	}
	moved := `{"start":"2026-12-21T07:00:00Z","end":"2026-12-21T15:00:00Z","breaks":[]}`
	if a := f.post("/scheduled-shifts/"+id+"/reschedules", moved); a.status != 200 {
		t.Fatalf("move = %d %s", a.status, a.body)
	}
	second := f.withKey("POST", "/scheduled-shifts/"+id+"/reschedules", same, "same-window")
	if second.status != 200 || second.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("the retry after another move = %d replayed=%q %s", second.status, second.header.Get("Idempotency-Replayed"), second.body)
	}
}

// failOnceShifts answers calendar.ErrConcurrentUpdate on the first Save, like a lost optimistic race.
type failOnceShifts struct {
	ports.ShiftRepo
	failed bool
}

func (r *failOnceShifts) Save(ctx context.Context, s *calendar.ScheduledShift, expected int64) error {
	if !r.failed {
		r.failed = true
		return calendar.ErrConcurrentUpdate
	}
	return r.ShiftRepo.Save(ctx, s, expected)
}

func TestConcurrentUpdateReleasesTheKeySoTheRetryExecutes(t *testing.T) {
	var repo *failOnceShifts
	f := newFixtureWith(t, func(d *usecases.Deps, _ *inboundhttp.Server) {
		repo = &failOnceShifts{ShiftRepo: d.Shifts}
		d.Shifts = repo
	})
	f.definePattern()
	body := `{"pattern_code":"DAY","date":"2026-12-21"}`
	first := f.withKey("POST", "/sites/WH1/scheduled-shifts", body, "race")
	if first.status != 409 || first.slug(t) != "concurrent-update" {
		t.Fatalf("first = %d %s", first.status, first.body)
	}
	second := f.withKey("POST", "/sites/WH1/scheduled-shifts", body, "race")
	if second.status != 201 || second.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("the retry = %d replayed=%q %s", second.status, second.header.Get("Idempotency-Replayed"), second.body)
	}
}

package a2a_test

import (
	"fmt"
	"sort"
	"testing"
)

// coverage_status over the roster, the open gaps and the open flex offers of a site.

func TestCoverageStatusAnswersTheRosterTheOpenGapsAndTheOpenOffers(t *testing.T) {
	h := newHarness(t).seed().roster()
	offer := h.vet()
	w := newWire(t, h.deps())

	got := w.skill(t, "coverage_status", map[string]any{"site": "WH1", "from": periodFrom, "to": periodTo})
	s := got.section(t, "coverageStatus")
	if got.Skill != "coverage_status" || text(s, "site") != "WH1" {
		t.Fatalf("answer = %+v", got)
	}
	checkRoster(t, s["schedule"].(map[string]any))
	checkGaps(t, list(t, s, "openGaps"), s["openGapsHasMore"])
	offers := list(t, s, "openFlexOffers")
	if len(offers) != 1 || text(offers[0].(map[string]any), "id") != offer || text(offers[0].(map[string]any), "kind") != "VET" {
		t.Fatalf("open offers = %+v", offers)
	}
	want := "WH1: PUBLISHED roster of 2 assignments (" + periodFrom + " to " + periodTo + "); 2 open gaps; 1 open flex offer"
	if got.text != want {
		t.Fatalf("summary = %q, want %q", got.text, want)
	}
}

func checkRoster(t *testing.T, sched map[string]any) {
	t.Helper()
	if text(sched, "status") != "PUBLISHED" || sched["assignmentCount"].(float64) != 2 || text(sched, "from") != periodFrom || text(sched, "to") != periodTo {
		t.Fatalf("schedule = %+v", sched)
	}
	var seen []string
	for _, a := range list(t, sched, "assignments") {
		m := a.(map[string]any)
		seen = append(seen, fmt.Sprintf("%s/%s/%s", text(m, "associateId"), text(m, "intendedPath"), text(m, "shiftDate")))
	}
	sort.Strings(seen)
	if fmt.Sprint(seen) != "[EMP-1042/PICK/2026-12-28 EMP-2001/PACK/2026-12-29]" {
		t.Fatalf("assignments = %v", seen)
	}
	if sched["assignmentsTruncated"] != false {
		t.Fatalf("a roster of two is not truncated: %+v", sched)
	}
}

func checkGaps(t *testing.T, gaps []any, hasMore any) {
	t.Helper()
	if len(gaps) != 2 || hasMore != false {
		t.Fatalf("open gaps = %+v", gaps)
	}
	for _, g := range gaps {
		row := g.(map[string]any)
		if row["gapHeads"].(float64) != 1 || row["requiredHeads"].(float64) != 2 || row["publishedHeads"].(float64) != 1 {
			t.Fatalf("gap row = %+v", row)
		}
	}
}

func TestCoverageStatusWithoutAPeriodAnswersNoRoster(t *testing.T) {
	h := newHarness(t).seed().roster()
	got := newWire(t, h.deps()).skill(t, "coverage_status", map[string]any{"site": "WH1"})
	s := got.section(t, "coverageStatus")
	if _, has := s["schedule"]; has {
		t.Fatalf("a roster appeared without a period: %+v", s["schedule"])
	}
	if len(list(t, s, "openGaps")) != 2 {
		t.Fatalf("open gaps = %+v", s["openGaps"])
	}
	if len(list(t, s, "openFlexOffers")) != 0 {
		t.Fatalf("open offers = %+v", s["openFlexOffers"])
	}
}

func TestCoverageStatusNarrowsToAPathAndPagesTheGapsWithinTheLimit(t *testing.T) {
	h := newHarness(t).seed().roster()
	w := newWire(t, h.deps())

	only := w.skill(t, "coverage_status", map[string]any{"site": "WH1", "pathId": "PACK"}).section(t, "coverageStatus")
	rows := list(t, only, "openGaps")
	if len(rows) != 1 || text(rows[0].(map[string]any), "pathId") != "PACK" {
		t.Fatalf("PACK gaps = %+v", rows)
	}

	paged := w.skill(t, "coverage_status", map[string]any{"site": "WH1", "limit": 1}).section(t, "coverageStatus")
	if len(list(t, paged, "openGaps")) != 1 || paged["openGapsHasMore"] != true {
		t.Fatalf("limit 1 = %+v", paged)
	}
}

func TestCoverageStatusOfAClosedSiteIsAnAnswerNotAnError(t *testing.T) {
	h := newHarness(t).seed().roster()
	got := newWire(t, h.deps()).skill(t, "coverage_status", map[string]any{"site": "WH9"})
	s := got.section(t, "coverageStatus")
	if len(list(t, s, "openGaps")) != 0 || len(list(t, s, "openFlexOffers")) != 0 {
		t.Fatalf("a site nobody planned holds %+v", s)
	}
}

func TestCoverageStatusOfOneOfferReadsItWithItsAcceptances(t *testing.T) {
	h := newHarness(t).seed().roster()
	offer := h.vet()
	w := newWire(t, h.deps())

	got := w.skill(t, "coverage_status", map[string]any{"flexOfferId": offer})
	o := got.section(t, "flexOffer")
	if text(o, "id") != offer || text(o, "state") != "OPEN" || o["headsOffered"].(float64) != 1 || o["headsAccepted"].(float64) != 0 {
		t.Fatalf("offer = %+v", o)
	}
	if len(list(t, o, "acceptances")) != 0 {
		t.Fatalf("acceptances = %+v", o["acceptances"])
	}
}

func TestCoverageStatusRefusalsAreAnsweredWithTheRESTProblems(t *testing.T) {
	h := newHarness(t).seed().roster()
	w := newWire(t, h.deps())
	for name, c := range map[string]struct {
		args   map[string]any
		status int
		slug   string
	}{
		"no roster for that period": {map[string]any{"site": "WH1", "from": "2027-02-01", "to": "2027-02-07"}, 404, "work-schedule-not-found"},
		"a period over 42 days":     {map[string]any{"site": "WH1", "from": "2026-12-01", "to": "2027-03-01"}, 422, "invalid-period"},
		"a bad site code":           {map[string]any{"site": "WH\x01"}, 422, "invalid-site-code"},
		"a bad date":                {map[string]any{"site": "WH1", "from": "tomorrow", "to": "2027-01-17"}, 422, "invalid-local-date"},
		"a bad path":                {map[string]any{"site": "WH1", "pathId": "PI\x01CK"}, 422, "invalid-qualification-name"},
		"an unknown offer":          {map[string]any{"flexOfferId": "0194f3c2-7b1a-7c3e-8a5d-000000000999"}, 404, "flex-offer-not-found"},
		"a bad offer id":            {map[string]any{"flexOfferId": "nope"}, 422, "invalid-flex-offer-id"},
	} {
		t.Run(name, func(t *testing.T) { w.skill(t, "coverage_status", c.args).wantProblem(t, c.status, c.slug) })
	}
}

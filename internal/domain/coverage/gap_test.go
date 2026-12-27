package coverage_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const (
	shiftA = shared.ScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-000000000001")
	shiftB = shared.ScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-000000000002")
)

var (
	t0   = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	keyA = coverage.Key{Shift: shiftA, Path: "PICK"}
)

func need(heads int, version int64) *coverage.Need {
	return &coverage.Need{Site: "WH1", Heads: heads, Version: version}
}

func TestGap_Boundaries(t *testing.T) {
	cases := []struct {
		name               string
		required, in, want int
	}{
		{"nothing required", 0, 0, 0},
		{"nothing required, somebody scheduled", 0, 3, 0},
		{"equal", 5, 5, 0},
		{"one short", 5, 4, 1},
		{"all short", 5, 0, 5},
		{"over-covered", 5, 9, 0},
	}
	for _, c := range cases {
		if got := coverage.Gap(c.required, c.in); got != c.want {
			t.Errorf("%s: Gap(%d,%d) = %d, want %d", c.name, c.required, c.in, got, c.want)
		}
	}
}

func TestShouldRaise_TheDecision(t *testing.T) {
	cases := []struct {
		name      string
		gap       int
		announced bool
		last      int
		mismatch  bool
		want      bool
	}{
		{"first computation with no gap raises nothing", 0, false, 0, false, false},
		{"first computation with a gap raises", 3, false, 0, false, true},
		{"unchanged gap raises nothing", 3, true, 3, false, false},
		{"gap up raises", 4, true, 3, false, true},
		{"gap down raises", 2, true, 3, false, true},
		{"gap to zero raises the closing", 0, true, 3, false, true},
		{"zero again raises nothing", 0, true, 0, false, false},
		{"back up after zero raises", 2, true, 0, false, true},
		{"a site mismatch raises nothing, first", 3, false, 0, true, false},
		{"a site mismatch raises nothing, changed", 5, true, 3, true, false},
	}
	for _, c := range cases {
		if got := coverage.ShouldRaise(c.gap, c.announced, c.last, c.mismatch); got != c.want {
			t.Errorf("%s: ShouldRaise = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRecompute_ANewRowStartsAtVersionOne(t *testing.T) {
	row, changed, raise, _ := coverage.Recompute(nil, keyA, "WH1", coverage.Measure{Need: need(5, 3), Published: 2, Draft: 1, ShiftSite: "WH1"}, t0)
	if !changed || !raise || row.Version != 1 || row.Gap != 3 || row.Required != 5 || row.RequiredVersion != 3 || row.Published != 2 || row.Draft != 1 {
		t.Fatalf("new row = %+v changed=%v raise=%v", row, changed, raise)
	}
	if !row.Announced || row.LastGap != 3 || !row.UpdatedAt.Equal(t0) || row.Site != "WH1" || row.SiteMismatch {
		t.Fatalf("new row announcement/stamp = %+v", row)
	}
}

func TestRecompute_NoPlanIsARowOfZeros(t *testing.T) {
	row, changed, raise, _ := coverage.Recompute(nil, keyA, "WH1", coverage.Measure{Published: 4, ShiftSite: "WH1"}, t0)
	if !changed || raise || row.Required != 0 || row.RequiredVersion != 0 || row.Gap != 0 || row.Published != 4 || row.Announced || row.Version != 1 {
		t.Fatalf("row without a plan = %+v changed=%v raise=%v", row, changed, raise)
	}
}

func TestRecompute_UnchangedFactsChangeNothing(t *testing.T) {
	first, _, _, _ := coverage.Recompute(nil, keyA, "WH1", coverage.Measure{Need: need(5, 3), Published: 5}, t0)
	later := t0.Add(time.Hour)
	again, changed, raise, _ := coverage.Recompute(&first, keyA, "WH1", coverage.Measure{Need: need(5, 3), Published: 5}, later)
	if changed || raise || again.Version != 1 || !again.UpdatedAt.Equal(t0) {
		t.Fatalf("an unchanged recompute moved the row: %+v changed=%v raise=%v", again, changed, raise)
	}
}

func TestRecompute_EachFactBumpsTheVersionOnce(t *testing.T) {
	base, _, _, _ := coverage.Recompute(nil, keyA, "WH1", coverage.Measure{Need: need(5, 3), Published: 2, Draft: 1, ShiftSite: "WH1"}, t0)
	moves := map[string]coverage.Measure{
		"required":         {Need: need(6, 3), Published: 2, Draft: 1, ShiftSite: "WH1"},
		"required version": {Need: need(5, 4), Published: 2, Draft: 1, ShiftSite: "WH1"},
		"published":        {Need: need(5, 3), Published: 3, Draft: 1, ShiftSite: "WH1"},
		"draft":            {Need: need(5, 3), Published: 2, Draft: 2, ShiftSite: "WH1"},
		"site mismatch":    {Need: need(5, 3), Published: 2, Draft: 1, ShiftSite: "WH2"},
		"site":             {Need: &coverage.Need{Site: "WH2", Heads: 5, Version: 3}, Published: 2, Draft: 1, ShiftSite: "WH2"},
	}
	for name, m := range moves {
		next, changed, _, _ := coverage.Recompute(&base, keyA, "WH1", m, t0.Add(time.Minute))
		if !changed || next.Version != 2 || !next.UpdatedAt.Equal(t0.Add(time.Minute)) {
			t.Errorf("%s: changed=%v version=%d updated=%v", name, changed, next.Version, next.UpdatedAt)
		}
	}
}

func TestRecompute_AnUnknownShiftIsNotAMismatch(t *testing.T) {
	row, _, raise, _ := coverage.Recompute(nil, keyA, "WH1", coverage.Measure{Need: need(2, 1)}, t0)
	if row.SiteMismatch || !raise {
		t.Fatalf("a plan whose shift is not here: %+v raise=%v", row, raise)
	}
}

func TestRecompute_AMismatchIsKeptAndNeverAnnounced(t *testing.T) {
	row, changed, raise, _ := coverage.Recompute(nil, keyA, "WH1", coverage.Measure{Need: need(2, 1), ShiftSite: "WH2"}, t0)
	if !row.SiteMismatch || !changed || raise || row.Announced || row.Gap != 2 {
		t.Fatalf("mismatch row = %+v changed=%v raise=%v", row, changed, raise)
	}
}

func TestRecompute_AClosingIsRaisedOnceAndTheRowRemembersIt(t *testing.T) {
	steps := []struct {
		name      string
		published int
		raise     bool
		gap       int
	}{
		{"opens", 1, true, 4},
		{"unchanged heads, one more draft is not a gap change", 1, false, 4},
		{"narrows", 3, true, 2},
		{"closes", 5, true, 0},
		{"over-covered stays closed", 7, false, 0},
		{"reopens", 4, true, 1},
	}
	var row *coverage.Row
	at := t0
	for _, s := range steps {
		at = at.Add(time.Minute)
		next, _, raise, _ := coverage.Recompute(row, keyA, "WH1", coverage.Measure{Need: need(5, 1), Published: s.published}, at)
		if raise != s.raise || next.Gap != s.gap {
			t.Fatalf("%s: raise=%v gap=%d, want raise=%v gap=%d", s.name, raise, next.Gap, s.raise, s.gap)
		}
		row = &next
	}
}

func TestRecompute_AFirstComputationOfAClosedGapRaisesNothingEvenAfterAPlanArrives(t *testing.T) {
	row, _, raise, _ := coverage.Recompute(nil, keyA, "WH1", coverage.Measure{Need: need(2, 1), Published: 2}, t0)
	if raise || row.Announced {
		t.Fatalf("a plan already covered: %+v raise=%v", row, raise)
	}
}

func TestRow_EventCarriesTheRowAtItsVersion(t *testing.T) {
	row, _, _, _ := coverage.Recompute(nil, keyA, "WH1", coverage.Measure{Need: need(5, 3), Published: 2}, t0)
	ev := row.Event(t0)
	want := coverage.CoverageGapDetected{Site: "WH1", ScheduledShiftId: shiftA, Path: "PICK", Required: 5, Published: 2, Gap: 3, RequiredVersion: 3, Version: 1, OccurredAt: t0}
	if ev != want || ev.EventName() != "CoverageGapDetected" {
		t.Fatalf("event = %+v", ev)
	}
}

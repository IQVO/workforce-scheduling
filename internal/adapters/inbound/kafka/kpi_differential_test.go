package kafka

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/kpistream"
)

// renderFor is every report of the harness's store over January 2027 as of the stream's instant, in the text of the recomputation.
func (h *kpiHarness) renderFor(t *testing.T, site string) string {
	t.Helper()
	w, err := kpi.NewWindow(shared.LocalDate{Year: 2027, Month: 1, Day: 1}, shared.LocalDate{Year: 2027, Month: 1, Day: 31})
	if err != nil {
		t.Fatal(err)
	}
	f := kpiFilter()
	f.Site, f.Window, f.AsOf, f.Limit = shared.SiteCode(site), w, kpistream.AsOf, 100000
	ctx := context.Background()
	cov, e1 := h.store.Coverage(ctx, f)
	stab, e2 := h.store.Stability(ctx, f)
	adh, e3 := h.store.Adherence(ctx, f)
	flex, e4 := h.store.Flex(ctx, f)
	days, e5 := h.store.OvertimeDays(ctx, f)
	weeks, e6 := h.store.OvertimeWeeks(ctx, f)
	for _, err := range []error{e1, e2, e3, e4, e5, e6} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return kpistream.Render(cov, stab, adh, flex, days, weeks)
}

// A recorded stream, as a topic holds it (out of order, some messages twice, types the projection ignores in between), goes through
// the real consumer into the store, and every report equals what a plain recomputation from the stream says. Many seeds, so the
// order of the policies against the assignments (which decides what is counted) is drawn many ways.
func TestEveryReportEqualsTheRecomputationFromTheRecordedStream(t *testing.T) {
	for seed := int64(1); seed <= 12; seed++ {
		stream := kpistream.Generate(seed, 40)
		h := newKPIHarness(t)
		h.mustRun(t, stream...)
		for _, site := range []string{kpistream.SiteA, kpistream.SiteB} {
			if got, want := h.renderFor(t, site), kpistream.Expected(site, stream); got != want {
				t.Fatalf("seed %d, site %s: the reports differ from the recomputation\n--- reports\n%s\n--- recomputed\n%s", seed, site, got, want)
			}
		}
	}
}

// Replaying the same recorded stream from offset 0 into an empty store gives the same figures, whatever the order of the policies
// against the assignments was: the policy read is the one held when the assignment arrives, and the order of a replay is the same.
func TestReplayingTheRecordedStreamFromTheStartGivesTheSameFigures(t *testing.T) {
	for seed := int64(20); seed < 26; seed++ {
		stream := kpistream.Generate(seed, 40)
		first, replay := newKPIHarness(t), newKPIHarness(t)
		first.mustRun(t, stream...)
		replay.mustRun(t, stream...)
		for _, site := range []string{kpistream.SiteA, kpistream.SiteB} {
			if a, b := first.renderFor(t, site), replay.renderFor(t, site); a != b || a == "" {
				t.Fatalf("seed %d, site %s: a replay from offset 0 differs\n%s\n---\n%s", seed, site, a, b)
			}
		}
	}
}

// Before and after: a key that was covered from its first computation never announced a gap, so a projection that reads the coverage
// from the gap announcements has no row for it, and one that reads CoverageEvaluated reports it at 100%.
func TestAFullyCoveredKeyIsInTheReportNowThatItIsEvaluated(t *testing.T) {
	covered := edited(t, golden(t, "coverage_evaluated_covered"), nil, nil)
	stream := [][]byte{golden(t, "shift_scheduled"), covered}
	after := newKPIHarness(t)
	after.mustRun(t, stream...)
	rows, err := after.store.Coverage(context.Background(), kpiFilter())
	if err != nil || len(rows) != 1 {
		t.Fatalf("after: %+v, %v", rows, err)
	}
	if c, ok := rows[0].Coverage(); !ok || c != 1 || rows[0].Required != 15 || rows[0].GapAlerts != 0 {
		t.Fatalf("after: the fully covered key reads %+v (coverage %v)", rows[0], c)
	}
	// the stream as the gap announcements alone told it: nothing was said of this key, so the old report had no row
	before := newKPIHarness(t)
	before.mustRun(t, golden(t, "shift_scheduled"))
	if rows, _ := before.store.Coverage(context.Background(), kpiFilter()); len(rows) != 0 {
		t.Fatalf("before: %+v", rows)
	}
}

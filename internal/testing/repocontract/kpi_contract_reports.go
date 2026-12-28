package repocontract

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func (h *kpiHarness) plan(n int, path string, required, published int, version int64) {
	h.t.Helper()
	h.apply(kpi.CoverageFact{Site: h.site, Shift: kpiShift(n), Path: shared.QualificationName(path), Required: required, Published: published, Version: version})
}

func kpiCoverageCases() []kpiCase {
	return []kpiCase{
		{"kpi-coverage-sums-the-shifts-of-a-day-per-path-and-counts-at-most-what-is-required", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.shift(2, 0, "S2", 1, false)
			h.shift(3, 1, "S1", 1, false)
			h.plan(1, "PICK", 10, 4, 1)
			h.plan(2, "PICK", 5, 9, 1) // a surplus here does not pay for the gap on shift 1
			h.plan(1, "PACK", 3, 3, 1)
			h.plan(3, "PICK", 2, 2, 1)
			kpiFail(t, "coverage", h.coverage(h.filter(0, 6)), []kpi.CoverageRow{
				{Date: KPIDay, Path: "PACK", Required: 3, Published: 3, Counted: 3},
				{Date: KPIDay, Path: "PICK", Required: 15, Published: 13, Counted: 9},
				{Date: KPIDay.AddDays(1), Path: "PICK", Required: 2, Published: 2, Counted: 2},
			})
		}},
		{"kpi-coverage-leaves-out-another-site-a-cancelled-shift-and-a-plan-of-another-site", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.shift(2, 0, "S2", 1, true)
			h.apply(kpi.ShiftFact{Shift: kpiShift(3), Site: "WH2", Date: KPIDay, Code: "S1", Version: 1})
			h.plan(1, "PICK", 4, 4, 1)
			h.plan(2, "PICK", 8, 0, 1)
			h.apply(kpi.CoverageFact{Site: "WH2", Shift: kpiShift(3), Path: "PICK", Required: 9, Version: 1})
			h.apply(kpi.CoverageFact{Site: "WH2", Shift: kpiShift(1), Path: "PACK", Required: 7, Version: 1}) // the plan names another site than the shift
			kpiFail(t, "coverage", h.coverage(h.filter(0, 6)), []kpi.CoverageRow{{Date: KPIDay, Path: "PICK", Required: 4, Published: 4, Counted: 4}})
		}},
		{"kpi-coverage-window-includes-both-of-its-ends", func(t *testing.T, h *kpiHarness) {
			for i, d := range []int{-1, 0, 6, 7} {
				h.shift(i+1, d, "S1", 1, false)
				h.plan(i+1, "PICK", 1, 1, 1)
			}
			got := h.coverage(h.filter(0, 6))
			if len(got) != 2 || !got[0].Date.Equal(KPIDay) || !got[1].Date.Equal(KPIDay.AddDays(6)) {
				t.Fatalf("a window of day 0 to 6 holds %+v: want exactly the days 0 and 6", got)
			}
		}},
		{"kpi-coverage-waits-for-its-shift-and-keeps-the-highest-version", func(t *testing.T, h *kpiHarness) {
			h.plan(1, "PICK", 5, 1, 1) // the plan arrives before the shift
			kpiFail(t, "before the shift", h.coverage(h.filter(0, 6)), nil)
			h.shift(1, 0, "S1", 1, false)
			h.plan(1, "PICK", 5, 3, 3)
			h.plan(1, "PICK", 5, 2, 2) // an older one arrives late
			h.plan(1, "PICK", 5, 4, 3) // an equal version is not news
			kpiFail(t, "after", h.coverage(h.filter(0, 6)), []kpi.CoverageRow{{Date: KPIDay, Path: "PICK", Required: 5, Published: 3, Counted: 3}})
		}},
		{"kpi-coverage-orders-paths-by-their-bytes", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			for _, p := range []string{"pack", "Pick", "PICK", "Pack"} {
				h.plan(1, p, 1, 1, 1)
			}
			var got []string
			for _, r := range h.coverage(h.filter(0, 0)) {
				got = append(got, r.Path.String())
			}
			want := []string{"PICK", "Pack", "Pick", "pack"}
			for i := range want {
				if i >= len(got) || got[i] != want[i] {
					t.Fatalf("paths %v, want %v", got, want)
				}
			}
		}},
	}
}

func (h *kpiHarness) assign(n int, associate string, present, late bool, start time.Time, version int64) {
	h.t.Helper()
	h.apply(kpi.AssignmentFact{Site: h.site, Shift: kpiShift(n), Associate: shared.AssociateId(associate), Present: present, Late: late, Start: start, End: start.Add(8 * time.Hour), Version: version})
}

func (h *kpiHarness) miss(n int, associate string, outcome kpi.Outcome, version int64) {
	h.t.Helper()
	h.apply(kpi.MissFact{Site: h.site, Shift: kpiShift(n), Associate: shared.AssociateId(associate), Outcome: outcome, Version: version})
}

func kpiStabilityCases() []kpiCase {
	start := time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC)
	return []kpiCase{
		{"kpi-stability-counts-every-late-change-event-once-per-week", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)             // Monday
			h.shift(2, 6, "S1", 1, false)             // Sunday of the same week
			h.shift(3, 7, "S1", 1, false)             // Monday of the next
			h.assign(1, "A-1", true, true, start, 2)  // late add
			h.assign(1, "A-1", false, true, start, 3) // late removal of the same assignment
			h.assign(1, "A-1", true, true, start, 4)  // and again: a late change is an event, three of them
			h.assign(2, "A-2", true, false, start, 2) // not late
			h.assign(2, "A-3", false, true, start, 2) // late removal
			h.assign(3, "A-1", true, true, start, 2)
			kpiFail(t, "stability", h.stability(h.filter(0, 13)), []kpi.StabilityRow{
				{Week: KPIDay, Added: 2, Removed: 2},
				{Week: KPIDay.AddDays(7), Added: 1},
			})
		}},
		{"kpi-stability-counts-a-stale-event-and-never-a-redelivery", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.assign(1, "A-1", true, true, start, 5)
			h.assign(1, "A-1", false, true, start, 4) // older: no state change, still a late change that happened
			a := kpi.AssignmentFact{Site: h.site, Shift: kpiShift(1), Associate: "A-9", Present: true, Late: true, Start: start, End: start.Add(8 * time.Hour), Version: 1}
			h.applyAs("redelivered", a)
			h.applyAs("redelivered", a)
			kpiFail(t, "stability", h.stability(h.filter(0, 6)), []kpi.StabilityRow{{Week: KPIDay, Added: 2, Removed: 1}})
		}},
		{"kpi-stability-waits-for-its-shift-and-leaves-out-another-site-and-the-outside-of-the-window", func(t *testing.T, h *kpiHarness) {
			h.assign(1, "A-1", true, true, start, 2)
			kpiFail(t, "before the shift", h.stability(h.filter(0, 6)), nil)
			h.shift(1, 0, "S1", 1, false)
			h.apply(kpi.ShiftFact{Shift: kpiShift(2), Site: "WH2", Date: KPIDay, Code: "S1", Version: 1})
			h.apply(kpi.AssignmentFact{Site: "WH2", Shift: kpiShift(2), Associate: "A-1", Present: true, Late: true, Start: start, End: start.Add(8 * time.Hour), Version: 2})
			h.shift(3, 30, "S1", 1, false)
			h.assign(3, "A-1", true, true, start, 2)
			kpiFail(t, "stability", h.stability(h.filter(0, 6)), []kpi.StabilityRow{{Week: KPIDay, Added: 1}})
		}},
	}
}

func kpiAdherenceCases() []kpiCase {
	start := time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC)
	return []kpiCase{
		{"kpi-adherence-counts-heads-and-the-final-miss-of-each", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			for _, a := range []string{"A-1", "A-2", "A-3", "A-4"} {
				h.assign(1, a, true, false, start, 1)
			}
			h.miss(1, "A-1", kpi.OutcomeNoShow, 5)
			h.miss(1, "A-2", kpi.OutcomeLate, 5)
			h.miss(1, "A-3", kpi.OutcomeNoShow, 5)
			h.miss(1, "A-3", kpi.OutcomeLate, 6) // a no show that turned into a late start counts once, as late
			h.miss(1, "A-3", kpi.OutcomeNoShow, 4)
			kpiFail(t, "adherence", h.adherence(h.filter(0, 6)), []kpi.AdherenceRow{{Date: KPIDay, Shift: "S1", Heads: 4, NoShows: 1, Late: 2}})
		}},
		{"kpi-adherence-counts-a-miss-only-for-an-assignment-that-stands", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.miss(1, "A-1", kpi.OutcomeNoShow, 5) // the miss arrives before the assignment
			kpiFail(t, "miss alone", h.adherence(h.filter(0, 6)), nil)
			h.assign(1, "A-1", true, false, start, 1)
			h.assign(1, "A-2", true, false, start, 1)
			h.miss(1, "A-2", kpi.OutcomeLate, 5)
			h.assign(1, "A-2", false, false, start, 2) // taken off the shift afterwards
			kpiFail(t, "adherence", h.adherence(h.filter(0, 6)), []kpi.AdherenceRow{{Date: KPIDay, Shift: "S1", Heads: 1, NoShows: 1}})
			h.assign(1, "A-2", true, false, start, 1) // an older assignment arrives late: A-2 stays off
			kpiFail(t, "stale", h.adherence(h.filter(0, 6)), []kpi.AdherenceRow{{Date: KPIDay, Shift: "S1", Heads: 1, NoShows: 1}})
		}},
		{"kpi-adherence-counts-heads-of-the-shifts-that-have-started", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.assign(1, "A-1", true, false, start, 1)
			f := h.filter(0, 6)
			f.AsOf = start.Add(-time.Nanosecond)
			kpiFail(t, "before the start", h.adherence(f), nil)
			f.AsOf = start // a shift that starts now has started
			kpiFail(t, "at the start", h.adherence(f), []kpi.AdherenceRow{{Date: KPIDay, Shift: "S1", Heads: 1}})
		}},
		{"kpi-adherence-is-per-shift-in-byte-order-and-leaves-out-a-cancelled-shift", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.shift(2, 0, "N1", 1, false)
			h.shift(3, 0, "C1", 1, true)
			h.assign(1, "A-1", true, false, start, 1)
			h.assign(2, "A-1", true, false, start, 1)
			h.assign(3, "A-2", true, false, start, 1)
			kpiFail(t, "adherence", h.adherence(h.filter(0, 6)), []kpi.AdherenceRow{
				{Date: KPIDay, Shift: "N1", Heads: 1}, {Date: KPIDay, Shift: "S1", Heads: 1},
			})
		}},
	}
}

func (h *kpiHarness) offer(id string, shift int, kind kpi.OfferKind, offered, accepted int, reason string, version int64) {
	h.t.Helper()
	h.apply(kpi.OfferFact{Site: h.site, Offer: id, Shift: kpiShift(shift), Path: "PICK", Kind: kind, Offered: offered, Accepted: accepted, Closed: reason != "", Reason: reason, Version: version})
}

func kpiFlexCases() []kpiCase {
	return []kpiCase{
		{"kpi-flex-counts-offers-filled-and-the-heads-of-the-offers-that-ended", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.shift(2, 1, "S1", 1, false)
			h.offer("v1", 1, kpi.KindVET, 2, 0, "", 1)
			h.offer("v1", 1, kpi.KindVET, 2, 2, "", 2)
			h.offer("v1", 1, kpi.KindVET, 2, 2, "FILLED", 3)
			h.offer("v2", 1, kpi.KindVET, 3, 1, "GAP_CLOSED", 2)
			h.offer("v3", 1, kpi.KindVET, 4, 1, "", 2) // still open: opened, not ended
			h.offer("t1", 1, kpi.KindVTO, 2, 1, "", 2) // a VTO counts every head, open or ended
			h.offer("t2", 1, kpi.KindVTO, 3, 3, "FILLED", 3)
			h.offer("v4", 2, kpi.KindVET, 1, 0, "WITHDRAWN", 2)
			kpiFail(t, "flex", h.flex(h.filter(0, 6)), []kpi.FlexRow{
				{Date: KPIDay, VetOpened: 3, VetFilled: 1, VetEndedHeadsOffered: 5, VetEndedHeadsAccepted: 3, VtoOpened: 2, VtoHeadsOffered: 5, VtoHeadsAccepted: 4},
				{Date: KPIDay.AddDays(1), VetOpened: 1, VetEndedHeadsOffered: 1},
			})
		}},
		{"kpi-flex-keeps-the-highest-version-of-an-offer-whatever-the-order", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.offer("v1", 1, kpi.KindVET, 2, 2, "FILLED", 3) // the close arrives first
			h.offer("v1", 1, kpi.KindVET, 2, 1, "", 2)       // the acceptance arrives late
			h.offer("v1", 1, kpi.KindVET, 2, 0, "", 1)
			kpiFail(t, "flex", h.flex(h.filter(0, 6)), []kpi.FlexRow{{Date: KPIDay, VetOpened: 1, VetFilled: 1, VetEndedHeadsOffered: 2, VetEndedHeadsAccepted: 2}})
		}},
		{"kpi-flex-waits-for-its-shift-and-leaves-out-another-site", func(t *testing.T, h *kpiHarness) {
			h.offer("v1", 1, kpi.KindVET, 2, 0, "", 1)
			kpiFail(t, "before the shift", h.flex(h.filter(0, 6)), nil)
			h.shift(1, 0, "S1", 1, false)
			h.apply(kpi.ShiftFact{Shift: kpiShift(2), Site: "WH2", Date: KPIDay, Code: "S1", Version: 1})
			h.apply(kpi.OfferFact{Site: "WH2", Offer: "w1", Shift: kpiShift(2), Path: "PICK", Kind: kpi.KindVET, Offered: 1, Version: 1})
			kpiFail(t, "flex", h.flex(h.filter(0, 6)), []kpi.FlexRow{{Date: KPIDay, VetOpened: 1}})
		}},
	}
}

func kpiPagingCases() []kpiCase {
	return []kpiCase{
		{"kpi-a-page-is-the-rows-after-the-cursor-in-order-and-the-pages-add-up-to-the-list", kpiPagesAddUp},
		{"kpi-a-summary-is-the-sum-of-the-rows-of-every-report", kpiSummaryIsTheSum},
	}
}

func kpiPagesAddUp(t *testing.T, h *kpiHarness) {
	for d := range 4 {
		h.shift(d+1, d, "S1", 1, false)
		for _, p := range []string{"A", "B", "C"} {
			h.plan(d+1, p, 3, 2, 1)
		}
	}
	all := h.coverage(h.filter(0, 6))
	if len(all) != 12 {
		t.Fatalf("coverage rows = %d, want 12", len(all))
	}
	var walked []kpi.CoverageRow
	f := h.filter(0, 6)
	f.Limit = 5
	for range 5 {
		page := h.coverage(f)
		if len(page) > 5 {
			t.Fatalf("a page of limit 5 holds %d rows", len(page))
		}
		walked = append(walked, page...)
		if len(page) < 5 {
			break
		}
		last := page[len(page)-1]
		f.After = repository.KPICursor{Date: last.Date, Key: last.Path.String()}
	}
	kpiFail(t, "the pages", walked, all)
}

func kpiSummaryIsTheSum(t *testing.T, h *kpiHarness) {
	start := time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC)
	h.rule(480, 1)
	for d := range 3 {
		h.shift(d+1, d*3, "S1", 1, false)
		h.plan(d+1, "PICK", 6, 4+d, 1)
		h.assign(d+1, "A-1", true, true, start, 2)
		h.assign(d+1, "A-2", true, false, start, 2)
		h.miss(d+1, "A-2", kpi.OutcomeNoShow, 3)
		h.offer("v"+string(rune('0'+d)), d+1, kpi.KindVET, 2, d, "FILLED", 2)
	}
	f := h.filter(0, 20)
	want := kpi.Summary{Site: f.Site, Window: f.Window}
	for _, r := range h.coverage(f) {
		want.Coverage.Add(r)
	}
	for _, r := range h.stability(f) {
		want.Stability.Add(r)
	}
	for _, r := range h.adherence(f) {
		want.Adherence.Add(r)
	}
	for _, r := range h.flex(f) {
		want.Flex.Add(r)
	}
	for _, r := range h.overtimeDays(f) {
		want.Overtime.Add(r)
	}
	want.RegularDefined = true
	got := h.summary(f)
	if got != want {
		t.Fatalf("summary %+v, want the sum of the rows %+v", got, want)
	}
	if got.Coverage.Required != 18 || got.Adherence.Heads != 6 || got.Stability.Added != 3 || got.Flex.VetOpened != 3 || got.Overtime.Heads != 6 || got.Overtime.ScheduledMinutes != 6*480 {
		t.Fatalf("summary %+v does not hold what the facts said", got)
	}
}

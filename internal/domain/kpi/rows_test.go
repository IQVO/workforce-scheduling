package kpi_test

import (
	"math"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestRatioIsUndefinedWithoutADenominator(t *testing.T) {
	for name, c := range map[string]struct {
		num, den int
		want     float64
		ok       bool
	}{
		"nothing over nothing":     {0, 0, 0, false},
		"something over nothing":   {3, 0, 0, false},
		"a negative denominator":   {1, -2, 0, false},
		"nothing of something":     {0, 5, 0, true},
		"all of it":                {5, 5, 1, true},
		"three of four":            {3, 4, 0.75, true},
		"one of one":               {1, 1, 1, true},
		"a denominator of exactly": {1, 1000, 0.001, true},
	} {
		got, ok := kpi.Ratio(c.num, c.den)
		if ok != c.ok || got != c.want {
			t.Errorf("%s: Ratio(%d, %d) = %v, %v; want %v, %v", name, c.num, c.den, got, ok, c.want, c.ok)
		}
	}
}

func TestCountedHeadsAreNeverMoreThanRequired(t *testing.T) {
	for name, c := range map[string]struct{ required, published, want int }{
		"a gap":      {10, 6, 6},
		"exact":      {10, 10, 10},
		"a surplus":  {10, 14, 10},
		"no plan":    {0, 4, 0},
		"no heads":   {5, 0, 0},
		"both zero":  {0, 0, 0},
		"one short":  {10, 9, 9},
		"one longer": {10, 11, 10},
	} {
		if got := kpi.Counted(c.required, c.published); got != c.want {
			t.Errorf("%s: Counted(%d, %d) = %d, want %d", name, c.required, c.published, got, c.want)
		}
	}
}

func TestCoverageRowFormulas(t *testing.T) {
	d := shared.LocalDate{Year: 2027, Month: 1, Day: 4}
	for name, c := range map[string]struct {
		row                kpi.CoverageRow
		gap, surplus       int
		coverage           float64
		coverageDefined    bool
		scheduledPublished int
	}{
		"a gap":     {kpi.CoverageRow{Date: d, Path: "PICK", Required: 10, Published: 6, Counted: 6}, 4, 0, 0.6, true, 6},
		"a surplus": {kpi.CoverageRow{Date: d, Path: "PICK", Required: 10, Published: 14, Counted: 10}, 0, 4, 1, true, 14},
		"covered":   {kpi.CoverageRow{Date: d, Path: "PICK", Required: 7, Published: 7, Counted: 7}, 0, 0, 1, true, 7},
		"no demand": {kpi.CoverageRow{Date: d, Path: "PICK", Required: 0, Published: 3, Counted: 0}, 0, 3, 0, false, 3},
	} {
		if got := c.row.Gap(); got != c.gap {
			t.Errorf("%s: Gap = %d, want %d", name, got, c.gap)
		}
		if got := c.row.Surplus(); got != c.surplus {
			t.Errorf("%s: Surplus = %d, want %d", name, got, c.surplus)
		}
		got, ok := c.row.Coverage()
		if ok != c.coverageDefined || math.Abs(got-c.coverage) > 1e-12 {
			t.Errorf("%s: Coverage = %v, %v; want %v, %v", name, got, ok, c.coverage, c.coverageDefined)
		}
	}
}

func TestCoverageTotalsAreTheSumOfTheRowsAndTheirRatioIsTheRatioOfTheSums(t *testing.T) {
	d := shared.LocalDate{Year: 2027, Month: 1, Day: 4}
	var tot kpi.CoverageTotals
	tot.Add(kpi.CoverageRow{Date: d, Path: "A", Required: 10, Published: 5, Counted: 5})
	tot.Add(kpi.CoverageRow{Date: d, Path: "B", Required: 10, Published: 20, Counted: 10})
	if tot.Required != 20 || tot.Published != 25 || tot.Counted != 15 {
		t.Fatalf("totals = %+v, want 20 required, 25 published, 15 counted", tot)
	}
	// 15 of 20: the surplus of B does not pay for the gap of A.
	if got, ok := tot.Coverage(); !ok || got != 0.75 {
		t.Errorf("Coverage = %v, %v; want 0.75", got, ok)
	}
	if tot.Gap() != 5 || tot.Surplus() != 10 {
		t.Errorf("gap %d surplus %d, want 5 and 10", tot.Gap(), tot.Surplus())
	}
	var none kpi.CoverageTotals
	if _, ok := none.Coverage(); ok {
		t.Error("no demand has no coverage figure")
	}
}

func TestStabilityRows(t *testing.T) {
	r := kpi.StabilityRow{Week: shared.LocalDate{Year: 2027, Month: 1, Day: 4}, Added: 3, Removed: 2}
	if r.LateChanges() != 5 {
		t.Errorf("LateChanges = %d, want 5", r.LateChanges())
	}
	var tot kpi.StabilityTotals
	tot.Add(r)
	tot.Add(kpi.StabilityRow{Added: 1, Removed: 4})
	if tot.Added != 4 || tot.Removed != 6 || tot.LateChanges() != 10 {
		t.Errorf("totals = %+v (%d), want 4 added 6 removed 10 in all", tot, tot.LateChanges())
	}
}

func TestAdherenceRowRates(t *testing.T) {
	r := kpi.AdherenceRow{Heads: 20, NoShows: 3, Late: 2}
	if r.Misses() != 5 {
		t.Errorf("Misses = %d, want 5", r.Misses())
	}
	ns, ok := r.NoShowRate()
	if !ok || ns != 0.15 {
		t.Errorf("NoShowRate = %v, %v; want 0.15", ns, ok)
	}
	late, ok := r.LateRate()
	if !ok || late != 0.1 {
		t.Errorf("LateRate = %v, %v; want 0.1", late, ok)
	}
	miss, ok := r.MissRate()
	if !ok || miss != 0.25 {
		t.Errorf("MissRate = %v, %v; want 0.25", miss, ok)
	}
	for _, f := range []func() (float64, bool){kpi.AdherenceRow{}.NoShowRate, kpi.AdherenceRow{}.LateRate, kpi.AdherenceRow{}.MissRate} {
		if _, ok := f(); ok {
			t.Error("a shift with no heads has no rate")
		}
	}
}

func TestAdherenceTotalsHaveTheRatesOfTheirSums(t *testing.T) {
	var tot kpi.AdherenceTotals
	tot.Add(kpi.AdherenceRow{Heads: 20, NoShows: 3, Late: 2})
	tot.Add(kpi.AdherenceRow{Heads: 10, NoShows: 1})
	if tot.Heads != 30 || tot.NoShows != 4 || tot.Late != 2 {
		t.Errorf("totals = %+v", tot)
	}
	if got, ok := tot.NoShowRate(); !ok || math.Abs(got-4.0/30) > 1e-12 {
		t.Errorf("total NoShowRate = %v, %v", got, ok)
	}
	if got, ok := tot.LateRate(); !ok || math.Abs(got-2.0/30) > 1e-12 {
		t.Errorf("total LateRate = %v, %v", got, ok)
	}
	if got, ok := tot.MissRate(); !ok || math.Abs(got-6.0/30) > 1e-12 {
		t.Errorf("total MissRate = %v, %v", got, ok)
	}
}

func TestFlexRowRates(t *testing.T) {
	r := kpi.FlexRow{VetOpened: 5, VetFilled: 2, VetEndedHeadsOffered: 12, VetEndedHeadsAccepted: 9, VtoOpened: 3, VtoHeadsOffered: 8, VtoHeadsAccepted: 2}
	if got, ok := r.VetFillRate(); !ok || got != 0.4 {
		t.Errorf("VetFillRate = %v, %v; want 0.4 (2 filled of 5 opened)", got, ok)
	}
	if got, ok := r.VetHeadFillRate(); !ok || got != 0.75 {
		t.Errorf("VetHeadFillRate = %v, %v; want 0.75 (9 of 12 heads)", got, ok)
	}
	if got, ok := r.VtoUptake(); !ok || got != 0.25 {
		t.Errorf("VtoUptake = %v, %v; want 0.25 (2 of 8 heads)", got, ok)
	}
	var zero kpi.FlexRow
	for name, f := range map[string]func() (float64, bool){"fill": zero.VetFillRate, "heads": zero.VetHeadFillRate, "uptake": zero.VtoUptake} {
		if _, ok := f(); ok {
			t.Errorf("%s: no offers, no rate", name)
		}
	}
	var tot kpi.FlexTotals
	tot.Add(r)
	tot.Add(kpi.FlexRow{VetOpened: 1, VetFilled: 1, VetEndedHeadsOffered: 3, VetEndedHeadsAccepted: 3, VtoOpened: 1, VtoHeadsOffered: 2, VtoHeadsAccepted: 2})
	want := kpi.FlexRow{VetOpened: 6, VetFilled: 3, VetEndedHeadsOffered: 15, VetEndedHeadsAccepted: 12, VtoOpened: 4, VtoHeadsOffered: 10, VtoHeadsAccepted: 4}
	if tot.FlexRow != want {
		t.Errorf("totals = %+v, want %+v", tot.FlexRow, want)
	}
	if got, _ := tot.VetFillRate(); got != 0.5 {
		t.Errorf("total VetFillRate = %v, want 0.5", got)
	}
}

func TestWeekStartIsTheMondayOfTheIsoWeek(t *testing.T) {
	monday := shared.LocalDate{Year: 2027, Month: 1, Day: 4}
	for i := range 7 {
		d := monday.AddDays(i)
		if got := kpi.WeekStart(d); got != monday {
			t.Errorf("WeekStart(%s, %s) = %s, want %s", d, d.Weekday(), got, monday)
		}
	}
	if got := kpi.WeekStart(shared.LocalDate{Year: 2027, Month: 1, Day: 3}); got != (shared.LocalDate{Year: 2026, Month: 12, Day: 28}) {
		t.Errorf("Sunday 2027-01-03 belongs to the week of 2026-12-28, got %s", got)
	}
}

func TestOvertimeIsNotAvailableAndNamesTheFieldItNeeds(t *testing.T) {
	o := kpi.OvertimeShare()
	if o.Available || o.MissingField == "" || o.Reason == "" {
		t.Fatalf("overtime = %+v: it must say it is not available, why and which field is missing", o)
	}
}

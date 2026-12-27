package kpi_test

import (
	"math"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func drawCoverageRow(t *rapid.T, label string) kpi.CoverageRow {
	required := rapid.IntRange(0, 60).Draw(t, label+"required")
	published := rapid.IntRange(0, 90).Draw(t, label+"published")
	return kpi.CoverageRow{Date: day, Path: "PICK", Required: required, Published: published, Counted: kpi.Counted(required, published)}
}

// A coverage figure is a share of the heads a plan requires: it lies in [0,1] whenever something is required, is undefined
// (never 0, never NaN) when nothing is, and the gap and the counted heads add up to the requirement.
func TestPropCoverageIsAShareInZeroToOneAndDefinedOnlyWhereSomethingIsRequired(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		r := drawCoverageRow(t, "row")
		got, ok := r.Coverage()
		if r.Required == 0 {
			if ok {
				t.Fatalf("no requirement but a coverage %v", got)
			}
			return
		}
		if !ok || math.IsNaN(got) || math.IsInf(got, 0) || got < 0 || got > 1 {
			t.Fatalf("coverage %v, %v of %+v is not a share", got, ok, r)
		}
		if r.Gap()+r.Counted != r.Required || r.Surplus() < 0 || r.Gap() < 0 {
			t.Fatalf("gap %d + counted %d != required %d (surplus %d)", r.Gap(), r.Counted, r.Required, r.Surplus())
		}
		if r.Counted+r.Surplus() != r.Published {
			t.Fatalf("counted %d + surplus %d != published %d", r.Counted, r.Surplus(), r.Published)
		}
	})
}

// The totals of a set of rows are the sums of their parts, in any order, and the ratio of the totals is the ratio of the sums
// (not the mean of the ratios).
func TestPropTotalsAreTheSumOfTheParts(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(0, 25).Draw(t, "rows")
		rows := make([]kpi.CoverageRow, n)
		var wantReq, wantPub, wantCnt int
		var tot kpi.CoverageTotals
		for i := range rows {
			rows[i] = drawCoverageRow(t, "r")
			wantReq, wantPub, wantCnt = wantReq+rows[i].Required, wantPub+rows[i].Published, wantCnt+rows[i].Counted
			tot.Add(rows[i])
		}
		if tot.Required != wantReq || tot.Published != wantPub || tot.Counted != wantCnt {
			t.Fatalf("totals %+v, want %d %d %d", tot, wantReq, wantPub, wantCnt)
		}
		got, ok := tot.Coverage()
		if wantReq == 0 {
			if ok {
				t.Fatal("a coverage over no requirement")
			}
			return
		}
		if want := float64(wantCnt) / float64(wantReq); !ok || got != want || got > 1 {
			t.Fatalf("total coverage %v, want %v", got, want)
		}
	})
}

// The no show and late rates share one denominator, so they add up to the miss rate, which is a share of the heads: it never
// exceeds 1 while the misses are heads, and nothing divides by zero.
func TestPropAdherenceRatesAddUp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		heads := rapid.IntRange(0, 80).Draw(t, "heads")
		noShows := rapid.IntRange(0, heads).Draw(t, "noShows")
		late := rapid.IntRange(0, heads-noShows).Draw(t, "late")
		r := kpi.AdherenceRow{Heads: heads, NoShows: noShows, Late: late}
		ns, okN := r.NoShowRate()
		lt, okL := r.LateRate()
		ms, okM := r.MissRate()
		if heads == 0 {
			if okN || okL || okM {
				t.Fatal("a rate over no heads")
			}
			return
		}
		if !okN || !okL || !okM {
			t.Fatal("a rate over some heads is undefined")
		}
		if math.Abs(ns+lt-ms) > 1e-12 || ms < 0 || ms > 1 || ns > ms || lt > ms {
			t.Fatalf("rates %v + %v vs %v out of %+v", ns, lt, ms, r)
		}
	})
}

// Flex rates are shares of what was offered: filled never exceeds opened, accepted never exceeds offered.
func TestPropFlexRatesAreShares(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		opened := rapid.IntRange(0, 40).Draw(t, "opened")
		filled := rapid.IntRange(0, opened).Draw(t, "filled")
		offered := rapid.IntRange(0, 200).Draw(t, "offered")
		accepted := rapid.IntRange(0, offered).Draw(t, "accepted")
		r := kpi.FlexRow{VetOpened: opened, VetFilled: filled, VetEndedHeadsOffered: offered, VetEndedHeadsAccepted: accepted, VtoOpened: opened, VtoHeadsOffered: offered, VtoHeadsAccepted: accepted}
		for name, f := range map[string]func() (float64, bool){"fill": r.VetFillRate, "head": r.VetHeadFillRate, "uptake": r.VtoUptake} {
			v, ok := f()
			denominator := opened
			if name != "fill" {
				denominator = offered
			}
			if (denominator == 0) == ok {
				t.Fatalf("%s: defined=%v with a denominator of %d", name, ok, denominator)
			}
			if ok && (v < 0 || v > 1 || math.IsNaN(v)) {
				t.Fatalf("%s: %v is not a share", name, v)
			}
		}
	})
}

// The week of any day is the Monday on or before it, at most six days back.
func TestPropWeekStartIsTheMondayOnOrBefore(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		d := shared.LocalDate{Year: 2027, Month: 1, Day: 1}.AddDays(rapid.IntRange(-400, 400).Draw(t, "offset"))
		w := kpi.WeekStart(d)
		back := w.DaysUntil(d)
		if w.Weekday() != 1 || back < 0 || back > 6 {
			t.Fatalf("WeekStart(%s) = %s (%s), %d days back", d, w, w.Weekday(), back)
		}
	})
}

// The reference of an associate never holds the id, whatever the id.
func TestPropAnAssociateRefHidesTheId(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		id := shared.AssociateId(rapid.StringMatching(`[A-Za-z0-9]{6,20}`).Draw(t, "id"))
		ref := kpi.AssociateRef(id)
		if len(ref) != 32 || contains(ref, id.String()) {
			t.Fatalf("reference %q of %q", ref, id)
		}
	})
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

package kpi_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The overtime of one head on one shift is the minutes of the shift beyond the regular shift; a site with none has none.
func TestOvertimeOfOneHeadIsTheMinutesBeyondTheRegularShift(t *testing.T) {
	for _, c := range []struct {
		name            string
		minutes, normal int
		want            int
	}{
		{"a shift longer than the regular one", 600, 480, 120},
		{"a shift of exactly the regular length", 480, 480, 0},
		{"one minute over", 481, 480, 1},
		{"a shorter shift is never negative", 360, 480, 0},
		{"no regular shift defined", 600, 0, 0},
		{"a night shift of twelve hours", 720, 420, 300},
		{"the real length, not a nominal eight hours", 540, 480, 60},
		{"a short shift against a nominal eight hours", 300, 480, 0},
		{"the shortest regular shift the work rules accept", 480, 60, 420},
		{"a regular shift below the shortest one is still a threshold, not none", 480, 1, 479},
	} {
		if got := kpi.OvertimeOf(c.minutes, c.normal); got != c.want {
			t.Errorf("%s: OvertimeOf(%d, %d) = %d, want %d", c.name, c.minutes, c.normal, got, c.want)
		}
	}
}

func TestAnOvertimeRowHasAShareOfTheScheduledMinutesAndNoneOverNothing(t *testing.T) {
	r := kpi.OvertimeRow{Date: day, Heads: 3, ScheduledMinutes: 1500, OvertimeMinutes: 300}
	if got, ok := r.Share(); !ok || got != 0.2 {
		t.Errorf("share = %v, %v; want 0.2", got, ok)
	}
	if _, ok := (kpi.OvertimeRow{Date: day, UncountedHeads: 4}).Share(); ok {
		t.Error("heads with no regular shift have no scheduled minutes to be a share of: undefined, not 0")
	}
	if got, ok := (kpi.OvertimeRow{Heads: 1, ScheduledMinutes: 480}).Share(); !ok || got != 0 {
		t.Errorf("a day of regular heads is a defined 0, got %v, %v", got, ok)
	}
}

// The totals are sums and the share is the ratio of the sums, never the mean of the shares; the site is included once it counts.
func TestOvertimeTotalsAreTheSumAndTheShareIsTheRatioOfTheSums(t *testing.T) {
	var tot kpi.OvertimeTotals
	tot.Add(kpi.OvertimeRow{Heads: 1, ScheduledMinutes: 100, OvertimeMinutes: 100, UncountedHeads: 2})
	tot.Add(kpi.OvertimeRow{Heads: 9, ScheduledMinutes: 900, OvertimeMinutes: 0})
	if tot.Heads != 10 || tot.ScheduledMinutes != 1000 || tot.OvertimeMinutes != 100 || tot.UncountedHeads != 2 {
		t.Fatalf("totals %+v", tot)
	}
	if got, ok := tot.Share(); !ok || got != 0.1 {
		t.Errorf("share = %v, %v; the mean of the shares would be 0.5", got, ok)
	}
}

func TestTheOvertimeOfASiteIsAvailableOnlyWhereItHasARegularShift(t *testing.T) {
	for _, c := range []struct {
		name            string
		tot             kpi.OvertimeTotals
		currentRegular  bool
		available       bool
		sites           int
		reason, missing string
	}{
		{"no rule at all", kpi.OvertimeTotals{UncountedHeads: 5}, false, false, 0, kpi.ReasonNoRegularThreshold, kpi.MissingRegularShift},
		{"a rule that defines one", kpi.OvertimeTotals{}, true, true, 1, "", ""},
		{"heads counted under a rule since removed", kpi.OvertimeTotals{Heads: 2}, false, true, 1, "", ""},
		{"an empty window of a site with one", kpi.OvertimeTotals{}, true, true, 1, "", ""},
	} {
		a := c.tot.Availability(c.currentRegular)
		if a.Available != c.available || a.SitesIncluded != c.sites || a.Reason != c.reason || a.MissingField != c.missing {
			t.Errorf("%s: %+v", c.name, a)
		}
	}
}

func TestAWorkRuleFactIsAnEventOfASiteWithAnOptionalRegularShift(t *testing.T) {
	ok := kpi.WorkRuleFact{Site: "WH1", Regular: 480, Version: 2}
	for name, f := range map[string]kpi.WorkRuleFact{
		"with a regular shift": ok, "without": {Site: "WH1", Version: 1}, "an hour": {Site: "WH1", Regular: 60, Version: 1}, "the ceiling": {Site: "WH1", Regular: 960, Version: 1},
	} {
		if err := f.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, f := range map[string]kpi.WorkRuleFact{
		"no site": {Regular: 480, Version: 1}, "no version": {Site: "WH1", Regular: 480}, "below an hour": {Site: "WH1", Regular: 59, Version: 1},
		"over the ceiling": {Site: "WH1", Regular: 961, Version: 1}, "negative": {Site: "WH1", Regular: -1, Version: 1},
	} {
		if err := f.Validate(); !errors.Is(err, kpi.ErrInvalidFact) {
			t.Errorf("%s: %v, want ErrInvalidFact", name, err)
		}
	}
}

func TestAnAssignmentKnowsTheLengthOfItsShiftFromItsOwnWindow(t *testing.T) {
	start := time.Date(2026, 12, 7, 6, 0, 0, 0, time.UTC)
	f := kpi.AssignmentFact{Site: "WH1", Shift: "0194f3c2-7b1a-7c3e-8a5d-1234567890ab", Associate: "EMP-1", Present: true, Start: start, End: start.Add(10 * time.Hour), Version: 1}
	if err := f.Validate(); err != nil || f.Minutes() != 600 {
		t.Fatalf("%v, %d minutes", err, f.Minutes())
	}
	f.End = start.Add(16 * time.Hour)
	if err := f.Validate(); err != nil {
		t.Errorf("the longest shift the calendar allows: %v", err)
	}
	for name, end := range map[string]time.Time{"missing": {}, "at the start": start, "before the start": start.Add(-time.Hour), "a minute beyond sixteen hours": start.Add(16*time.Hour + time.Minute)} {
		f.End = end
		if err := f.Validate(); !errors.Is(err, kpi.ErrInvalidFact) {
			t.Errorf("an end %s: %v", name, err)
		}
	}
}

// For any head: the overtime is within the minutes of the shift; for any set of rows: the share is in [0,1], and it is the
// ratio of the sums.
func TestPropOvertimeIsWithinTheScheduledMinutesAndTheShareIsInZeroToOne(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		var tot kpi.OvertimeTotals
		var wantSched, wantOT int
		for i := range rapid.IntRange(0, 20).Draw(t, "rows") {
			r := drawOvertimeRow(t, day.AddDays(i))
			wantSched, wantOT = wantSched+r.ScheduledMinutes, wantOT+r.OvertimeMinutes
			tot.Add(r)
		}
		if tot.ScheduledMinutes != wantSched || tot.OvertimeMinutes != wantOT {
			t.Fatalf("totals %+v want %d %d", tot, wantSched, wantOT)
		}
		got, ok := tot.Share()
		if wantSched == 0 {
			if ok {
				t.Fatalf("a share %v over no minutes", got)
			}
			return
		}
		if !ok || math.IsNaN(got) || got < 0 || got > 1 || got != float64(wantOT)/float64(wantSched) {
			t.Fatalf("share %v, %v of %d over %d", got, ok, wantOT, wantSched)
		}
	})
}

// drawOvertimeRow draws a day of up to eight heads, each on a shift of its own length and regular shift, and checks that the
// overtime of every head is within the minutes of its shift.
func drawOvertimeRow(t *rapid.T, date shared.LocalDate) kpi.OvertimeRow {
	r := kpi.OvertimeRow{Date: date}
	for range rapid.IntRange(0, 8).Draw(t, "heads") {
		minutes := rapid.IntRange(0, 960).Draw(t, "minutes")
		regular := rapid.SampledFrom([]int{60, 240, 480, 600, 960}).Draw(t, "regular")
		ot := kpi.OvertimeOf(minutes, regular)
		if ot < 0 || ot > minutes {
			t.Fatalf("overtime %d of a shift of %d minutes over %d", ot, minutes, regular)
		}
		r.Heads++
		r.ScheduledMinutes += minutes
		r.OvertimeMinutes += ot
	}
	return r
}

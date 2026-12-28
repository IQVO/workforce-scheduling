package repocontract

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// rule sends the work rules of the harness's site with a regular shift (0 is none).
func (h *kpiHarness) rule(regular int, version int64) {
	h.t.Helper()
	h.apply(kpi.WorkRuleFact{Site: h.site, Regular: regular, Version: version})
}

// work puts the associate on the shift for the minutes, from the start, as a standing assignment.
func (h *kpiHarness) work(n int, associate string, start time.Time, minutes int, version int64) {
	h.t.Helper()
	h.apply(kpi.AssignmentFact{Site: h.site, Shift: kpiShift(n), Associate: shared.AssociateId(associate), Present: true, Start: start, End: start.Add(time.Duration(minutes) * time.Minute), Version: version})
}

func (h *kpiHarness) overtimeDays(f repository.KPIFilter) []kpi.OvertimeRow {
	h.t.Helper()
	rows, err := h.env.Reader.OvertimeDays(context.Background(), f)
	if err != nil {
		h.t.Fatal(err)
	}
	return rows
}

func (h *kpiHarness) overtimeWeeks(f repository.KPIFilter) []kpi.OvertimeRow {
	h.t.Helper()
	rows, err := h.env.Reader.OvertimeWeeks(context.Background(), f)
	if err != nil {
		h.t.Fatal(err)
	}
	return rows
}

func kpiOvertimeCases() []kpiCase {
	return append(kpiOvertimeMeaningCases(), kpiOvertimeWindowCases()...)
}

var kpiOvertimeStart = time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC)

func kpiOvertimeMeaningCases() []kpiCase {
	start := kpiOvertimeStart
	return []kpiCase{
		{"kpi-overtime-is-the-minutes-of-each-head-beyond-the-regular-shift", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.shift(2, 0, "S2", 1, false)
			h.rule(480, 1)
			h.work(1, "A-1", start, 600, 1) // 120 over
			h.work(1, "A-2", start, 480, 1) // exactly regular
			h.work(2, "A-1", start, 300, 1) // a short shift is never negative
			kpiFail(t, "overtime", h.overtimeDays(h.filter(0, 6)), []kpi.OvertimeRow{{Date: KPIDay, Heads: 3, ScheduledMinutes: 1380, OvertimeMinutes: 120}})
			s := h.summary(h.filter(0, 6))
			if s.Overtime != (kpi.OvertimeTotals{Heads: 3, ScheduledMinutes: 1380, OvertimeMinutes: 120}) || !s.RegularDefined {
				t.Fatalf("summary overtime %+v defined=%v", s.Overtime, s.RegularDefined)
			}
		}},
		{"kpi-overtime-uses-the-real-length-of-the-shift-and-never-a-nominal-day", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.rule(420, 1)
			h.work(1, "A-1", start, 720, 1)
			kpiFail(t, "overtime", h.overtimeDays(h.filter(0, 0)), []kpi.OvertimeRow{{Date: KPIDay, Heads: 1, ScheduledMinutes: 720, OvertimeMinutes: 300}})
		}},
		{"kpi-overtime-takes-the-policy-in-effect-when-the-assignment-is-projected", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.work(1, "A-0", start, 600, 1) // before any policy: no regular shift, counted apart
			h.rule(480, 1)
			h.work(1, "A-1", start, 600, 1)
			h.rule(360, 2) // a stricter policy afterwards changes nothing already projected
			h.work(1, "A-2", start, 600, 1)
			kpiFail(t, "overtime", h.overtimeDays(h.filter(0, 0)), []kpi.OvertimeRow{{Date: KPIDay, Heads: 2, ScheduledMinutes: 1200, OvertimeMinutes: 120 + 240, UncountedHeads: 1}})
		}},
		{"kpi-overtime-ignores-an-older-policy-that-arrives-late-and-a-policy-of-another-site", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.rule(480, 2)
			h.rule(300, 1) // late and older
			h.apply(kpi.WorkRuleFact{Site: "WH2", Regular: 60, Version: 9})
			h.work(1, "A-1", start, 600, 1)
			kpiFail(t, "overtime", h.overtimeDays(h.filter(0, 0)), []kpi.OvertimeRow{{Date: KPIDay, Heads: 1, ScheduledMinutes: 600, OvertimeMinutes: 120}})
		}},
		{"kpi-a-site-without-a-regular-shift-has-heads-and-no-minutes", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.rule(0, 1)
			h.work(1, "A-1", start, 600, 1)
			kpiFail(t, "overtime", h.overtimeDays(h.filter(0, 0)), []kpi.OvertimeRow{{Date: KPIDay, UncountedHeads: 1}})
			s := h.summary(h.filter(0, 0))
			if s.RegularDefined || s.Overtime.Heads != 0 || s.Overtime.UncountedHeads != 1 || s.Overtime.Availability(s.RegularDefined).Available {
				t.Fatalf("summary %+v defined=%v", s.Overtime, s.RegularDefined)
			}
			h.rule(480, 2)
			if s := h.summary(h.filter(0, 0)); !s.RegularDefined || !s.Overtime.Availability(s.RegularDefined).Available {
				t.Fatalf("a site that defines one now is available: %+v", s)
			}
		}},
	}
}

func kpiOvertimeWindowCases() []kpiCase {
	start := kpiOvertimeStart
	return []kpiCase{
		{"kpi-overtime-follows-the-newest-version-of-an-assignment-and-ignores-an-older-one-that-arrives-late", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.rule(480, 1)
			h.work(1, "A-1", start, 480, 1)
			h.rule(360, 2)
			h.work(1, "A-1", start, 600, 2) // the shift was re-timed: its minutes and the policy now in effect are read again
			kpiFail(t, "newest", h.overtimeDays(h.filter(0, 0)), []kpi.OvertimeRow{{Date: KPIDay, Heads: 1, ScheduledMinutes: 600, OvertimeMinutes: 240}})
			h.work(1, "A-1", start, 300, 1) // late and older
			kpiFail(t, "late older", h.overtimeDays(h.filter(0, 0)), []kpi.OvertimeRow{{Date: KPIDay, Heads: 1, ScheduledMinutes: 600, OvertimeMinutes: 240}})
		}},
		{"kpi-overtime-counts-standing-heads-of-shifts-that-stand-in-the-window-only", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.shift(2, 0, "S2", 1, true) // cancelled
			h.shift(3, 8, "S1", 1, false)
			h.rule(480, 1)
			h.work(1, "A-1", start, 600, 1)
			h.work(2, "A-1", start, 600, 1)
			h.work(3, "A-1", start, 600, 1)
			h.assign(1, "A-2", false, false, start, 2) // removed: not a head
			kpiFail(t, "overtime", h.overtimeDays(h.filter(0, 6)), []kpi.OvertimeRow{{Date: KPIDay, Heads: 1, ScheduledMinutes: 600, OvertimeMinutes: 120}})
		}},
		{"kpi-overtime-by-week-sums-the-days-of-an-iso-week", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false) // Monday
			h.shift(2, 6, "S1", 1, false) // Sunday of the same week
			h.shift(3, 7, "S1", 1, false) // the next Monday
			h.rule(480, 1)
			h.work(1, "A-1", start, 600, 1)
			h.work(2, "A-1", start, 540, 1)
			h.work(3, "A-1", start, 480, 1)
			kpiFail(t, "by week", h.overtimeWeeks(h.filter(0, 13)), []kpi.OvertimeRow{
				{Date: KPIDay, Heads: 2, ScheduledMinutes: 1140, OvertimeMinutes: 180},
				{Date: KPIDay.AddDays(7), Heads: 1, ScheduledMinutes: 480},
			})
			kpiFail(t, "the second page", h.overtimeWeeks(repository.KPIFilter{Site: h.site, Window: h.filter(0, 13).Window, AsOf: kpiNoon, Limit: 5, After: repository.KPICursor{Date: KPIDay}}),
				[]kpi.OvertimeRow{{Date: KPIDay.AddDays(7), Heads: 1, ScheduledMinutes: 480}})
		}},
		{"kpi-overtime-pages-by-day-and-its-summary-is-the-sum-of-its-days", func(t *testing.T, h *kpiHarness) {
			h.rule(480, 1)
			for i := range 5 {
				h.shift(i+1, i, "S1", 1, false)
				h.work(i+1, "A-1", start, 480+60*i, 1)
			}
			all := h.overtimeDays(h.filter(0, 6))
			if len(all) != 5 {
				t.Fatalf("days = %+v", all)
			}
			var sum kpi.OvertimeTotals
			for _, r := range all {
				sum.Add(r)
			}
			if got := h.summary(h.filter(0, 6)).Overtime; got != sum || sum.OvertimeMinutes != 60*(0+1+2+3+4) {
				t.Fatalf("summary %+v, days sum %+v", got, sum)
			}
			f := h.filter(0, 6)
			f.Limit, f.After = 2, repository.KPICursor{Date: KPIDay.AddDays(1)}
			kpiFail(t, "a page", h.overtimeDays(f), all[2:4])
		}},
	}
}

func kpiGapCases() []kpiCase {
	gap := func(h *kpiHarness, n, gap int, version int64) {
		h.t.Helper()
		h.apply(kpi.GapFact{Site: h.site, Shift: kpiShift(n), Path: "PICK", Gap: gap, Version: version})
	}
	return []kpiCase{
		{"kpi-gap-alerts-count-the-keys-whose-last-announcement-is-open", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.shift(2, 0, "S2", 1, false)
			h.plan(1, "PICK", 10, 4, 2)
			h.plan(2, "PICK", 3, 3, 1)
			gap(h, 1, 6, 2)
			gap(h, 2, 0, 1)
			kpiFail(t, "open", h.coverage(h.filter(0, 6)), []kpi.CoverageRow{{Date: KPIDay, Path: "PICK", Required: 13, Published: 7, Counted: 7, GapAlerts: 1}})
			gap(h, 1, 0, 3) // closed
			gap(h, 1, 6, 2) // an older announcement arrives late and does not reopen it
			kpiFail(t, "closed", h.coverage(h.filter(0, 6)), []kpi.CoverageRow{{Date: KPIDay, Path: "PICK", Required: 13, Published: 7, Counted: 7}})
			if got := h.summary(h.filter(0, 6)).Coverage.GapAlerts; got != 0 {
				t.Fatalf("summary gap alerts = %d", got)
			}
		}},
		{"kpi-a-gap-announcement-alone-is-not-coverage", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			gap(h, 1, 5, 1)
			kpiFail(t, "no evaluation yet", h.coverage(h.filter(0, 6)), nil)
			if got := h.summary(h.filter(0, 6)).Coverage; got != (kpi.CoverageTotals{}) {
				t.Fatalf("summary %+v", got)
			}
			h.plan(1, "PICK", 5, 0, 1)
			kpiFail(t, "once evaluated", h.coverage(h.filter(0, 6)), []kpi.CoverageRow{{Date: KPIDay, Path: "PICK", Required: 5, GapAlerts: 1}})
		}},
		{"kpi-a-fully-covered-key-is-coverage-without-any-gap-announcement", func(t *testing.T, h *kpiHarness) {
			h.shift(1, 0, "S1", 1, false)
			h.plan(1, "PICK", 4, 4, 1)
			kpiFail(t, "covered", h.coverage(h.filter(0, 6)), []kpi.CoverageRow{{Date: KPIDay, Path: "PICK", Required: 4, Published: 4, Counted: 4}})
			if c, ok := h.summary(h.filter(0, 6)).Coverage.Coverage(); !ok || c != 1 {
				t.Fatalf("coverage = %v, %v", c, ok)
			}
		}},
	}
}

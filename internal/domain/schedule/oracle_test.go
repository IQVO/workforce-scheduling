package schedule_test

import (
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The oracle decides the rules by brute force and by other means than the aggregate: weeks by the ISO
// calendar of the standard library, runs of days by a scan over day numbers, rest by comparing every pair.

type naiveShift struct {
	date shared.LocalDate
	w    schedule.Window
}

func dayNumber(d shared.LocalDate) int {
	return int(time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func isoWeek(d shared.LocalDate) string {
	y, w := time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC).ISOWeek()
	return fmt.Sprintf("%d-%d", y, w)
}

func naiveOverlap(a, b schedule.Window) bool {
	return a.Start.Before(b.End) && b.Start.Before(a.End)
}

// naiveBreaks lists, in the order of the rules, the rules the candidate breaks next to the other shifts of
// the associate.
func naiveBreaks(home shared.SiteCode, site shared.SiteCode, cand naiveShift, path shared.QualificationName, held bool, blocked, timeOff []schedule.Window, others []naiveShift, p *rules.Rules) []error {
	var out []error
	if home != site {
		out = append(out, schedule.ErrHomeSiteMismatch)
	}
	if path != "" && !held {
		out = append(out, schedule.ErrQualificationMissing)
	}
	for _, b := range blocked {
		if naiveOverlap(b, cand.w) {
			out = append(out, schedule.ErrAssociateUnavailable)
			break
		}
	}
	for _, b := range timeOff {
		if naiveOverlap(b, cand.w) {
			out = append(out, schedule.ErrAssignmentInsideTimeOff)
			break
		}
	}
	for _, o := range others {
		if naiveOverlap(o.w, cand.w) {
			out = append(out, schedule.ErrDoubleBooked)
			break
		}
	}
	if p == nil {
		return out
	}
	return append(out, naiveLimits(cand, others, *p)...)
}

func naiveLimits(cand naiveShift, others []naiveShift, p rules.Rules) []error {
	var out []error
	for _, o := range others {
		if !naiveOverlap(o.w, cand.w) && naiveGap(o.w, cand.w) < p.MinRestMinutes {
			out = append(out, schedule.ErrRestRule)
			break
		}
	}
	total := cand.w.Minutes()
	for _, o := range others {
		if isoWeek(o.date) == isoWeek(cand.date) {
			total += o.w.Minutes()
		}
	}
	if total > p.MaxWeeklyMinutes {
		out = append(out, schedule.ErrWeeklyMinutes)
	}
	if naiveRun(cand, others) > p.MaxConsecutiveDays {
		out = append(out, schedule.ErrConsecutiveDays)
	}
	return out
}

// naiveGap is the minutes between two windows that do not overlap.
func naiveGap(a, b schedule.Window) int {
	gap := a.Start.Sub(b.End)
	if gap < 0 {
		gap = b.Start.Sub(a.End)
	}
	return int(gap / time.Minute)
}

// naiveRun counts the days in a row around the candidate by scanning day numbers.
func naiveRun(cand naiveShift, others []naiveShift) int {
	worked := map[int]bool{dayNumber(cand.date): true}
	for _, o := range others {
		worked[dayNumber(o.date)] = true
	}
	run := 1
	for n := dayNumber(cand.date) - 1; worked[n]; n-- {
		run++
	}
	for n := dayNumber(cand.date) + 1; worked[n]; n++ {
		run++
	}
	return run
}

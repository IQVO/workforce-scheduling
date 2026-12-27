package proposal

import (
	"errors"
	"fmt"
	"slices"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// refusal is the kind of answer the roster gave a candidate it would not take.
type refusal uint8

const (
	// notQualified: the associate has no profile, is based elsewhere or does not hold the path on the day. Such an associate
	// is not a qualified one, so it is no reason for an unfilled gap.
	notQualified refusal = iota
	onTimeOff
	unavailable
	booked
	brokeRule
)

// classify reads what Assign answered. The roster reports the first rule an assignment breaks, so each associate counts once.
func classify(err error) (kind refusal, rule Rule, ok bool) {
	switch {
	case errors.Is(err, schedule.ErrNoProfile), errors.Is(err, schedule.ErrHomeSiteMismatch), errors.Is(err, schedule.ErrQualificationMissing):
		return notQualified, "", true
	case errors.Is(err, schedule.ErrAssignmentInsideTimeOff):
		return onTimeOff, "", true
	case errors.Is(err, schedule.ErrAssociateUnavailable):
		return unavailable, "", true
	case errors.Is(err, schedule.ErrDoubleBooked), errors.Is(err, schedule.ErrAlreadyAssigned):
		return booked, "", true
	case errors.Is(err, schedule.ErrRestRule):
		return brokeRule, RuleRest, true
	case errors.Is(err, schedule.ErrWeeklyMinutes):
		return brokeRule, RuleWeekly, true
	case errors.Is(err, schedule.ErrConsecutiveDays):
		return brokeRule, RuleConsecutive, true
	}
	return 0, "", false
}

// Generate computes a proposal. It is a pure function of the input: the same input gives the same output, whatever the order
// of the candidates and of the gaps, and it reads no clock and holds no state between calls.
func Generate(in Input) (Output, error) {
	if in.Now.IsZero() {
		return Output{}, fmt.Errorf("%w: the instant is the zero time", ErrInvalidInput)
	}
	work, err := schedule.Restore(in.Schedule)
	if err != nil {
		return Output{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	g := &generator{in: in, work: work, load: newLoad(in, work), cands: unique(in.Candidates), budget: in.MaxEvaluations}
	if g.budget <= 0 {
		g.budget = MaxEvaluations
	}
	out := Output{Truncated: in.CandidatesCut}
	for _, gap := range g.orderedGaps() {
		if err := g.fill(gap, &out); err != nil {
			return Output{}, err
		}
	}
	out.Evaluations = g.evaluations
	return out, nil
}

type generator struct {
	in          Input
	work        *schedule.WorkSchedule
	load        load
	cands       []shared.AssociateId
	budget      int
	evaluations int
	full        bool
	exhausted   bool
}

// orderedGaps drops what is not a gap and orders the rest by the day of the shift, its start, its id and the path. A shift
// the facts do not hold has no day: those go last, by id and path.
func (g *generator) orderedGaps() []Gap {
	var gaps []Gap
	for _, gap := range g.in.Gaps {
		if gap.Missing > 0 {
			gaps = append(gaps, gap)
		}
	}
	slices.SortStableFunc(gaps, func(a, b Gap) int { return g.compareGaps(a, b) })
	return gaps
}

func (g *generator) compareGaps(a, b Gap) int {
	sa, okA := g.in.Facts.Shifts[a.Shift]
	sb, okB := g.in.Facts.Shifts[b.Shift]
	switch {
	case okA && !okB:
		return -1
	case !okA && okB:
		return 1
	case okA && okB:
		if c := compareDays(sa.Date, sb.Date); c != 0 {
			return c
		}
		if c := sa.Window.Start.Compare(sb.Window.Start); c != 0 {
			return c
		}
	}
	if a.Shift != b.Shift {
		return compareStrings(a.Shift.String(), b.Shift.String())
	}
	return compareStrings(a.Path.String(), b.Path.String())
}

func compareDays(a, b shared.LocalDate) int {
	switch {
	case a.Before(b):
		return -1
	case a.After(b):
		return 1
	}
	return 0
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// unique drops a candidate named twice and keeps the order they came in: the order of the ranking is never the one of the input,
// because the ranking ends on the associate id.
func unique(in []shared.AssociateId) []shared.AssociateId {
	seen := make(map[shared.AssociateId]bool, len(in))
	out := make([]shared.AssociateId, 0, len(in))
	for _, who := range in {
		if !seen[who] {
			seen[who] = true
			out = append(out, who)
		}
	}
	return out
}

// fill puts associates on one gap, the best first, and records what is left of it. An answer of the roster that is none of
// the refusals of a rule is a defect, not a reason, and is returned.
func (g *generator) fill(gap Gap, out *Output) error {
	shift, known := g.in.Facts.Shifts[gap.Shift]
	switch {
	case g.full:
		out.Unfilled = append(out.Unfilled, Unfilled{Shift: gap.Shift, Path: gap.Path, Missing: gap.Missing, Reason: ReasonScheduleFull})
		return nil
	case g.exhausted:
		out.Unfilled = append(out.Unfilled, Unfilled{Shift: gap.Shift, Path: gap.Path, Missing: gap.Missing, Reason: ReasonSearchLimitReached})
		return nil
	case !known || shift.Cancelled:
		out.Unfilled = append(out.Unfilled, Unfilled{Shift: gap.Shift, Path: gap.Path, Missing: gap.Missing, Reason: ReasonShiftNotSchedulable})
		return nil
	}
	left := func(reason Reason, missing int) {
		out.Unfilled = append(out.Unfilled, Unfilled{Shift: gap.Shift, Path: gap.Path, Missing: missing, Reason: reason})
	}
	var seen refusals
	missing, qualified := gap.Missing, 0
	for _, who := range g.load.ordered(g.cands, shift.Date) {
		if missing == 0 {
			break
		}
		if g.evaluations >= g.budget {
			g.exhausted, out.Truncated = true, true
			left(ReasonSearchLimitReached, missing)
			return nil
		}
		g.evaluations++
		err := g.work.Assign(schedule.Assignment{Associate: who, Shift: gap.Shift, IntendedPath: gap.Path}, g.in.Facts, g.in.Now)
		if err == nil {
			g.load.add(who, shift)
			out.Proposed = append(out.Proposed, Proposed{Associate: who, Shift: gap.Shift, Path: gap.Path, Date: shift.Date, Start: shift.Window.Start.UTC(), End: shift.Window.End.UTC()})
			missing--
			qualified++
			continue
		}
		switch kind, rule, ok := classify(err); {
		case errors.Is(err, schedule.ErrTooManyAssignments):
			g.full = true
			left(ReasonScheduleFull, missing)
			return nil
		case isShiftRefusal(err):
			left(ReasonShiftNotSchedulable, missing)
			return nil
		case !ok:
			return fmt.Errorf("the roster refused a candidate for a reason a proposal does not know: %w", err)
		case kind != notQualified:
			qualified++
			seen.add(kind, rule)
		}
	}
	if missing > 0 {
		reason, rule := g.reasonFor(qualified, &seen)
		out.Unfilled = append(out.Unfilled, Unfilled{Shift: gap.Shift, Path: gap.Path, Missing: missing, Reason: reason, Rule: rule})
	}
	return nil
}

func isShiftRefusal(err error) bool {
	return errors.Is(err, schedule.ErrShiftNotSchedulable) || errors.Is(err, schedule.ErrShiftOutsideSite) || errors.Is(err, schedule.ErrShiftOutsidePeriod)
}

package proposal

import (
	"cmp"
	"context"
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

// verdict is what a refusal of the roster means to a proposal.
type verdict uint8

const (
	// verdictReason: a candidate the roster would not take, for a reason that counts (or, notQualified, that does not).
	verdictReason verdict = iota
	// verdictFull: the schedule holds the most assignments it can.
	verdictFull
	// verdictShift: the shift cannot be in the schedule.
	verdictShift
	// verdictUnknown: a refusal this package has not been taught.
	verdictUnknown
)

// judge reads what Assign answered. Every refusal the roster can give is here or is a defect of the caller
// (TestEveryRefusalTheRosterCanGiveIsClassified names them all).
func judge(err error) (v verdict, kind refusal, rule Rule) {
	switch {
	case errors.Is(err, schedule.ErrTooManyAssignments):
		return verdictFull, 0, ""
	case isShiftRefusal(err):
		return verdictShift, 0, ""
	}
	kind, rule, ok := classify(err)
	if !ok {
		return verdictUnknown, 0, ""
	}
	return verdictReason, kind, rule
}

// Generate computes a proposal. It is a pure function of the input: the same input gives the same output, whatever the order
// of the candidates and of the gaps, and it reads no clock and holds no state between calls. It looks at the context between
// gaps and every checkEvery tries, and returns its error: a request nobody waits for any more stops.
func Generate(ctx context.Context, in Input) (Output, error) {
	if in.Now.IsZero() {
		return Output{}, fmt.Errorf("%w: the instant is the zero time", ErrInvalidInput)
	}
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	work, err := schedule.Restore(in.Schedule)
	if err != nil {
		return Output{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	g := &generator{in: in, work: work, load: newLoad(in, work), cands: unique(in.Candidates), budget: in.MaxEvaluations, maxWork: in.MaxWork, entries: len(in.Schedule.Assignments)}
	if g.budget <= 0 {
		g.budget = MaxEvaluations
	}
	if g.maxWork <= 0 {
		g.maxWork = MaxWork
	}
	var out Output
	for _, gap := range g.orderedGaps() {
		if err := ctx.Err(); err != nil {
			return Output{}, err
		}
		if err := g.fill(ctx, gap, &out); err != nil {
			return Output{}, err
		}
	}
	out.Evaluations, out.Work = g.evaluations, g.visited
	return out, nil
}

// checkEvery is how many tries pass between two looks at the context.
const checkEvery = 256

type generator struct {
	in          Input
	work        *schedule.WorkSchedule
	load        load
	cands       []shared.AssociateId
	budget      int
	maxWork     int
	entries     int // the entries of the schedule now: what a try of the roster walks
	evaluations int
	visited     int // the entries the tries have visited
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
	if okA != okB {
		if okA {
			return -1
		}
		return 1
	}
	if okA {
		if c := compareDays(sa.Date, sb.Date); c != 0 {
			return c
		}
		if c := sa.Window.Start.Compare(sb.Window.Start); c != 0 {
			return c
		}
	}
	return cmp.Or(cmp.Compare(a.Shift.String(), b.Shift.String()), cmp.Compare(a.Path.String(), b.Path.String()))
}

func compareDays(a, b shared.LocalDate) int {
	if a.Before(b) {
		return -1
	}
	if a.After(b) {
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
func (g *generator) fill(ctx context.Context, gap Gap, out *Output) error {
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
		visit := g.entries + 1
		if g.evaluations >= g.budget || g.visited+visit > g.maxWork {
			g.exhausted, out.Truncated = true, true
			left(ReasonSearchLimitReached, missing)
			return nil
		}
		if g.evaluations%checkEvery == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if g.in.CandidatesCut && g.mayComeAfterOneLeftOut(who) {
			out.Truncated = true // the uncut greedy may have tried one left out before this one
		}
		g.evaluations++
		g.visited += visit
		err := g.work.Assign(schedule.Assignment{Associate: who, Shift: gap.Shift, IntendedPath: gap.Path}, g.in.Facts, g.in.Now)
		if err == nil {
			g.load.add(who, shift)
			g.entries++
			out.Proposed = append(out.Proposed, Proposed{Associate: who, Shift: gap.Shift, Path: gap.Path, Date: shift.Date, Start: shift.Window.Start.UTC(), End: shift.Window.End.UTC()})
			missing--
			qualified++
			continue
		}
		verdict, kind, rule := judge(err)
		if errors.Is(err, schedule.ErrAlreadyAssigned) && g.notQualified(who, gap) {
			kind = notQualified // on the shift, but not qualified that day: the roster answers this first, the qualification is the reason
		}
		switch verdict {
		case verdictFull:
			g.full = true
			left(ReasonScheduleFull, missing)
			return nil
		case verdictShift:
			left(ReasonShiftNotSchedulable, missing)
			return nil
		case verdictUnknown:
			return fmt.Errorf("%w: %w", ErrUnclassifiedRefusal, err)
		}
		if kind != notQualified {
			qualified++
			seen.add(kind, rule)
		}
	}
	if missing > 0 {
		if g.in.CandidatesCut {
			out.Truncated = true // every kept associate was tried and the gap is open: the ones left out would have been tried next
		}
		reason, rule := g.reasonFor(qualified, &seen)
		out.Unfilled = append(out.Unfilled, Unfilled{Shift: gap.Shift, Path: gap.Path, Missing: missing, Reason: reason, Rule: rule})
	}
	return nil
}

// mayComeAfterOneLeftOut is whether an associate left out by the cut could rank ahead of the associate: one with fewer minutes
// than the floor never can, one with more always can, and one at the floor can unless the floor is nothing: an associate with
// no minutes in the window has no shift on any day of it, so against the ones left out with none it ties on the first two keys and
// the id decides, and the cut kept the lowest ids of that tie.
func (g *generator) mayComeAfterOneLeftOut(who shared.AssociateId) bool {
	m := g.load.minutes(who)
	return m > g.in.CutFloor || (m == g.in.CutFloor && g.in.CutFloor > 0)
}

// notQualified asks the roster what it says about the associate on a schedule that holds no assignment yet: the roster answers an
// associate who is on the shift already before it looks at the profile, the site and the qualification, and the proposal wants
// those. The question is put to the roster, never decided here.
func (g *generator) notQualified(who shared.AssociateId, gap Gap) bool {
	snap := g.in.Schedule
	snap.Assignments = nil
	empty, err := schedule.Restore(snap)
	if err != nil {
		return false
	}
	kind, _, known := classify(empty.Assign(schedule.Assignment{Associate: who, Shift: gap.Shift, IntendedPath: gap.Path}, g.in.Facts, g.in.Now))
	return known && kind == notQualified
}

func isShiftRefusal(err error) bool {
	return errors.Is(err, schedule.ErrShiftNotSchedulable) || errors.Is(err, schedule.ErrShiftOutsideSite) || errors.Is(err, schedule.ErrShiftOutsidePeriod)
}

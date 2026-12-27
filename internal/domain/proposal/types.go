package proposal

import (
	"errors"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The bounds of one proposal. They are documented in ADR 0020 and in the API description, and a request over the first two is
// refused, not cut: a planner is told, never handed a quietly smaller answer.
const (
	// MaxWindowDays is the longest window of a proposal, both ends included.
	MaxWindowDays = 14
	// MaxGaps is the most (shift, path) gaps one proposal reads.
	MaxGaps = 500
	// MaxQualified is the most associates of the site who hold one of the wanted paths on a day of the window that a proposal
	// reads: above it the request is refused (a proposal never quietly looks at fewer than there are).
	MaxQualified = 5000
	// MaxCandidates is the most associates one proposal tries: of the qualified ones, the MaxCandidates with the fewest minutes
	// already scheduled in the window (the associate id breaks a tie). See Select for when that cut can change the answer.
	MaxCandidates = 1000
	// MaxEvaluations is the most assignments one proposal tries against the rules of the roster, whatever the answer.
	MaxEvaluations = 50000
	// MaxWork is the most entries of the schedule one proposal visits in all its tries: a try of the roster's Assign walks every
	// entry of the schedule, so the tries alone do not bound the time. It is the cap of the CPU of a request, not of its tries.
	MaxWork = 5_000_000
)

// Reason is why a gap, or what is left of it, was not filled. The list is closed.
type Reason string

// The reasons of an unfilled gap.
const (
	// ReasonNoAssociateAtSite: no associate has the site as home site.
	ReasonNoAssociateAtSite Reason = "NO_ASSOCIATE_AT_SITE"
	// ReasonNoQualifiedAssociate: the site has associates, none holds the path on the day of the shift.
	ReasonNoQualifiedAssociate Reason = "NO_QUALIFIED_ASSOCIATE"
	// ReasonNotEnoughQualified: every associate who holds the path was put on the shift and the gap is larger than they are.
	ReasonNotEnoughQualified Reason = "NOT_ENOUGH_QUALIFIED"
	// ReasonAllQualifiedOnTimeOff: every qualified associate that is not on the shift is refused for approved time off.
	ReasonAllQualifiedOnTimeOff Reason = "ALL_QUALIFIED_ON_TIME_OFF"
	// ReasonAllQualifiedUnavailable: every one is refused for a window the associate cannot work.
	ReasonAllQualifiedUnavailable Reason = "ALL_QUALIFIED_UNAVAILABLE"
	// ReasonAllQualifiedBooked: every one is refused for a shift that overlaps (or because the associate is on this shift).
	ReasonAllQualifiedBooked Reason = "ALL_QUALIFIED_BOOKED"
	// ReasonAllQualifiedBreakAWorkRule: every one is refused for a work rule of the site; Unfilled.Rule names the first.
	ReasonAllQualifiedBreakAWorkRule Reason = "ALL_QUALIFIED_BREAK_A_WORK_RULE"
	// ReasonAllQualifiedBlocked: every one is refused, for more than one kind of reason (time off, a booking, a work rule).
	ReasonAllQualifiedBlocked Reason = "ALL_QUALIFIED_BLOCKED"
	// ReasonScheduleFull: the schedule holds the most assignments it can.
	ReasonScheduleFull Reason = "SCHEDULE_FULL"
	// ReasonShiftNotSchedulable: the shift is cancelled, unknown or not of the schedule.
	ReasonShiftNotSchedulable Reason = "SHIFT_NOT_SCHEDULABLE"
	// ReasonSearchLimitReached: the proposal stopped before it looked at the gap, or before it looked at all of it.
	ReasonSearchLimitReached Reason = "SEARCH_LIMIT_REACHED"
)

// Rule is a work rule of a site, named by the slug the roster answers when it refuses the assignment by hand.
type Rule string

// The work rules that can refuse an assignment, in the order the roster checks them.
const (
	RuleRest        Rule = "rest-rule-broken"
	RuleWeekly      Rule = "weekly-minutes-exceeded"
	RuleConsecutive Rule = "consecutive-days-exceeded"
)

// ruleOrder is the order the roster judges the rules in; the first one seen is the one an unfilled gap names.
var ruleOrder = []Rule{RuleRest, RuleWeekly, RuleConsecutive}

var (
	// ErrInvalidInput is returned for an input the generator cannot work from.
	ErrInvalidInput = errors.New("invalid proposal input")
	// ErrUnclassifiedRefusal is returned when the roster refuses a candidate for a reason the proposal does not know. It is
	// deliberate: a rule added to the roster that the proposal has not been taught fails the request (a 500, counted) rather
	// than becoming a wrong reason; TestEveryRefusalTheRosterCanGiveIsClassified fails first.
	ErrUnclassifiedRefusal = errors.New("the roster refused a candidate for a reason a proposal does not know")
)

// Gap is the heads still missing on one (shift, path): the heads the plan requires less the heads already on the roster for
// that path, draft and published.
type Gap struct {
	Shift   shared.ScheduledShiftId
	Path    shared.QualificationName
	Missing int
}

// Input is everything a proposal is computed from.
type Input struct {
	// Schedule is the roster the assignments are for, as it stands. The generator works on a copy and never changes it.
	Schedule schedule.Snapshot
	// Facts are what the roster judges an assignment by: the shifts of the gaps, the associates among the candidates (their
	// profile, the bookings in other schedules, the windows they cannot work, their approved time off) and the work rules.
	Facts schedule.Facts
	// From and To are the window of the proposal, both days included: the days the fairness of the ordering counts over.
	From, To shared.LocalDate
	// Gaps are the gaps to fill, in any order: the generator takes them by shift day, shift start, shift id and path.
	Gaps []Gap
	// Candidates are the associates to try, in any order.
	Candidates []shared.AssociateId
	// SiteHasAssociates is whether any associate has the site as home site; it tells an empty site from a site with no one qualified.
	SiteHasAssociates bool
	// CandidatesCut is whether qualified associates were left out of Candidates (see Select), and CutFloor the minutes in the
	// window of the best of them: the fewest of any associate left out. Both come from Select.
	CandidatesCut bool
	CutFloor      int
	// Now is the instant handed to the roster's own command; it decides nothing here.
	Now time.Time
	// MaxEvaluations bounds the tries (MaxEvaluations when not above zero) and MaxWork the entries they visit (MaxWork).
	MaxEvaluations int
	MaxWork        int
}

// Proposed is one assignment to add: the body the roster's add-assignment call takes, and the shift's day and window.
type Proposed struct {
	Associate shared.AssociateId
	Shift     shared.ScheduledShiftId
	Path      shared.QualificationName
	Date      shared.LocalDate
	Start     time.Time
	End       time.Time
}

// Unfilled is what is left of a gap, and why. Rule is set only for ReasonAllQualifiedBreakAWorkRule.
type Unfilled struct {
	Shift   shared.ScheduledShiftId
	Path    shared.QualificationName
	Missing int
	Reason  Reason
	Rule    Rule
}

// Output is a proposal. Proposed is in the order the assignments should be applied in; Unfilled is in the order of the gaps.
type Output struct {
	Proposed []Proposed
	Unfilled []Unfilled
	// Truncated is true exactly when the answer could differ from the one the same greedy gives when it tries every qualified
	// associate and has no budget: the tries or the work ran out, or the candidates were cut and a gap needed an associate
	// the cut left out (see Select).
	Truncated bool
	// Evaluations is how many assignments were tried against the rules, and Work the entries of the schedule they visited.
	Evaluations int
	Work        int
}

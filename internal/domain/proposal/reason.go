package proposal

import "slices"

// refusals counts, for the qualified associates a gap could not take, the kind of refusal each got, and which work rules were
// among them (a kind is met or not: how many of the associates met it is not a thing the reason depends on). Only the lookups are used to decide: the order of the rules is the roster's own (ruleOrder).
type refusals struct {
	kinds [5]bool
	rules map[Rule]bool
}

func (r *refusals) add(kind refusal, rule Rule) {
	r.kinds[kind] = true
	if kind == brokeRule {
		if r.rules == nil {
			r.rules = map[Rule]bool{}
		}
		r.rules[rule] = true
	}
}

// none reports whether no associate was refused.
func (r *refusals) none() bool { return !slices.Contains(r.kinds[:], true) }

// only reports whether every refusal is of the kind: the kind was met and no other was.
func (r *refusals) only(kind refusal) bool {
	if !r.kinds[kind] {
		return false
	}
	for other, met := range r.kinds {
		if met && refusal(other) != kind {
			return false
		}
	}
	return true
}

// firstRule is the first work rule, in the order the roster judges them in, that any of the refusals broke.
func (r *refusals) firstRule() Rule {
	for _, rule := range ruleOrder {
		if r.rules[rule] {
			return rule
		}
	}
	return ""
}

// reasonFor says why what is left of a gap is left. qualified is how many associates who hold the path were put on the
// shift or refused for another reason than not holding it.
func (g *generator) reasonFor(qualified int, seen *refusals) (Reason, Rule) {
	if qualified == 0 {
		if len(g.cands) == 0 && !g.in.SiteHasAssociates {
			return ReasonNoAssociateAtSite, ""
		}
		return ReasonNoQualifiedAssociate, ""
	}
	switch {
	case seen.none():
		return ReasonNotEnoughQualified, ""
	case seen.only(onTimeOff):
		return ReasonAllQualifiedOnTimeOff, ""
	case seen.only(unavailable):
		return ReasonAllQualifiedUnavailable, ""
	case seen.only(booked):
		return ReasonAllQualifiedBooked, ""
	case seen.only(brokeRule):
		return ReasonAllQualifiedBreakAWorkRule, seen.firstRule()
	}
	return ReasonAllQualifiedBlocked, ""
}

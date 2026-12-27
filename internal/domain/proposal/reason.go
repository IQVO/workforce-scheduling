package proposal

// refusals counts, for the qualified associates a gap could not take, the kind of refusal each got, and which work rules were
// among them. Only the lookups are used to decide: the order of the rules is the roster's own (ruleOrder).
type refusals struct {
	kinds [5]int
	rules map[Rule]bool
}

func (r *refusals) add(kind refusal, rule Rule) {
	r.kinds[kind]++
	if kind == brokeRule {
		if r.rules == nil {
			r.rules = map[Rule]bool{}
		}
		r.rules[rule] = true
	}
}

func (r *refusals) total() int {
	n := 0
	for _, k := range r.kinds {
		n += k
	}
	return n
}

// only reports whether every refusal is of the kind.
func (r *refusals) only(kind refusal) bool { return r.kinds[kind] == r.total() }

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
	case seen.total() == 0:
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

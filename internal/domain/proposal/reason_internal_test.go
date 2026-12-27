package proposal

import "testing"

func TestTheFirstRuleOfNoRefusalIsNone(t *testing.T) {
	var r refusals
	if got := r.firstRule(); got != "" {
		t.Fatalf("%q", got)
	}
	if !r.none() || r.only(booked) {
		t.Fatal("nothing met: none is true and no kind is the only one")
	}
	r.add(brokeRule, RuleWeekly)
	r.add(brokeRule, RuleRest)
	r.add(booked, "")
	if r.none() || r.only(brokeRule) || r.only(booked) || r.firstRule() != RuleRest {
		t.Fatalf("%+v first %q", r, r.firstRule())
	}
}

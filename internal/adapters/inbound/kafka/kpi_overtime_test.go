package kafka

import (
	"context"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// What the evaluated coverage, the work rules and an assignment must say, or the message is poison: it is parked with its cause
// and the loop goes on.
func TestAMessageOfTheOvertimeAndCoverageKeysThatBreaksItsContractIsDeadLettered(t *testing.T) {
	for name, bad := range map[string][]byte{
		"counted heads above the required ones":      edited(t, golden(t, "coverage_evaluated_partial"), nil, func(d map[string]any) { d["counted_heads"] = 15 }),
		"counted heads that are not the capped ones": edited(t, golden(t, "coverage_evaluated_covered"), nil, func(d map[string]any) { d["counted_heads"] = 14 }),
		"scheduled heads missing":                    edited(t, golden(t, "coverage_evaluated_partial"), nil, func(d map[string]any) { delete(d, "scheduled_heads") }),
		"negative scheduled heads":                   edited(t, golden(t, "coverage_evaluated_partial"), nil, func(d map[string]any) { d["scheduled_heads"] = -1; d["counted_heads"] = -1 }),
		"a gap announcement with no gap":             edited(t, golden(t, "coverage_gap_opened"), nil, func(d map[string]any) { delete(d, "gap_heads") }),
		"a negative gap":                             edited(t, golden(t, "coverage_gap_opened"), nil, func(d map[string]any) { d["gap_heads"] = -3 }),
		"a regular shift of nineteen minutes":        edited(t, golden(t, "work_rules_regular_shift"), nil, func(d map[string]any) { d["regular_shift_minutes"] = 19 }),
		"a regular shift above sixteen hours":        edited(t, golden(t, "work_rules_regular_shift"), nil, func(d map[string]any) { d["regular_shift_minutes"] = 961 }),
		"a regular shift of the wrong type":          edited(t, golden(t, "work_rules_regular_shift"), nil, func(d map[string]any) { d["regular_shift_minutes"] = "420" }),
		"work rules with no site":                    edited(t, golden(t, "work_rules_regular_shift"), nil, func(d map[string]any) { delete(d, "site") }),
		"an assignment with no end":                  edited(t, golden(t, "associate_scheduled_late"), nil, func(d map[string]any) { delete(d, "shift_end") }),
		"an assignment that ends before it starts":   edited(t, golden(t, "associate_scheduled_late"), nil, func(d map[string]any) { d["shift_end"] = "2026-12-23T10:00:00Z" }),
		"an assignment longer than sixteen hours":    edited(t, golden(t, "associate_scheduled_late"), nil, func(d map[string]any) { d["shift_end"] = "2026-12-24T03:01:00Z" }),
		"an assignment whose end is no instant":      edited(t, golden(t, "associate_scheduled_late"), nil, func(d map[string]any) { d["shift_end"] = "later" }),
	} {
		h := newKPIHarness(t)
		h.mustRun(t, bad, golden(t, "shift_cancelled"))
		if len(h.dlq.written) != 1 || h.observer.count(usecases.OutcomePoison) != 1 || h.observer.count(usecases.OutcomeApplied) != 1 || h.committed() != 2 {
			t.Errorf("%s: dead letters %d, poison %d, applied %d, committed %d; want 1, 1, 1, 2", name, len(h.dlq.written), h.observer.count(usecases.OutcomePoison), h.observer.count(usecases.OutcomeApplied), h.committed())
		}
	}
}

// An optional key that is null or absent is a site without a regular shift, not poison.
func TestAWorkRuleWithoutARegularShiftIsReadAsNone(t *testing.T) {
	for name, raw := range map[string][]byte{
		"absent": golden(t, "work_rules_changed"),
		"null":   edited(t, golden(t, "work_rules_changed"), nil, func(d map[string]any) { d["regular_shift_minutes"] = nil }),
	} {
		m, err := decodeKPI(raw)
		if err != nil || m == nil {
			t.Fatalf("%s: %v %v", name, m, err)
		}
		if err := m.fact.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The producer's own messages through the whole chain: the roster's eight-hour shift under the seven-hour regular shift of the
// policy is sixty minutes of overtime, and the same messages with the policy last are not (the policy in effect is the one held
// when the assignment is projected), whatever order the rest arrives in.
func TestTheProducerMessagesGiveTheOvertimeOfTheirShiftUnderThePolicyHeldWhenTheyAreProjected(t *testing.T) {
	shift := edited(t, golden(t, "shift_scheduled"), nil, func(d map[string]any) {
		d["scheduled_shift_id"], d["shift_date"] = "0194f3c2-7b1a-7c3e-8a5d-1234567890ad", "2026-12-23"
	})
	figures := func(msgs ...[]byte) (minutes, overtime, uncounted int) {
		h := newKPIHarness(t)
		h.mustRun(t, msgs...)
		sum, err := h.store.Summary(context.Background(), kpiFilter())
		if err != nil {
			t.Fatal(err)
		}
		return sum.Overtime.ScheduledMinutes, sum.Overtime.OvertimeMinutes, sum.Overtime.UncountedHeads
	}
	policy, assignment := golden(t, "work_rules_regular_shift"), golden(t, "associate_scheduled_late")
	if m, o, u := figures(policy, shift, assignment); m != 480 || o != 60 || u != 0 {
		t.Errorf("policy first: %d scheduled, %d overtime, %d uncounted; want 480, 60, 0", m, o, u)
	}
	if m, o, u := figures(shift, assignment, policy); m != 0 || o != 0 || u != 1 {
		t.Errorf("policy last: %d scheduled, %d overtime, %d uncounted; want 0, 0, 1", m, o, u)
	}
	if m, o, u := figures(shift, policy, assignment, golden(t, "work_rules_defined")); m != 480 || o != 60 || u != 0 {
		t.Errorf("an older policy that arrives last does not take the threshold away: %d, %d, %d", m, o, u)
	}
}

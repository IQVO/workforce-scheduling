package rules_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The model is the five values, the version, the last change time and the events expected.
type policyModel struct {
	rules   rules.Rules
	version int64
	updated time.Time
	defined time.Time
	pending []rules.Event
}

func drawRules(t *rapid.T) rules.Rules {
	// Draw mostly from a small set so that repeats (no change) are common, sometimes anywhere
	// including outside the bounds.
	if rapid.IntRange(0, 3).Draw(t, "small") > 0 {
		return rules.Rules{
			MaxShiftMinutes:     rapid.SampledFrom([]int{60, 480, 600, 960}).Draw(t, "shift"),
			MinRestMinutes:      rapid.SampledFrom([]int{0, 660}).Draw(t, "rest"),
			MaxWeeklyMinutes:    rapid.SampledFrom([]int{60, 600, 2400, 10080}).Draw(t, "weekly"),
			MaxConsecutiveDays:  rapid.SampledFrom([]int{1, 6}).Draw(t, "days"),
			PublishNoticeDays:   rapid.SampledFrom([]int{0, 14}).Draw(t, "notice"),
			RegularShiftMinutes: rapid.SampledFrom([]int{0, 0, 60, 480, 600}).Draw(t, "regular"),
		}
	}
	return rules.Rules{
		MaxShiftMinutes: rapid.IntRange(-5, 1000).Draw(t, "shift"), MinRestMinutes: rapid.IntRange(-5, 3000).Draw(t, "rest"),
		MaxWeeklyMinutes: rapid.IntRange(-5, 10200).Draw(t, "weekly"), MaxConsecutiveDays: rapid.IntRange(-2, 40).Draw(t, "days"),
		PublishNoticeDays: rapid.IntRange(-2, 70).Draw(t, "notice"), RegularShiftMinutes: rapid.IntRange(-2, 1000).Draw(t, "regular"),
	}
}

// naiveValid is the rule written out again, field by field, with no shared code.
func naiveValid(r rules.Rules) bool {
	in := func(v, lo, hi int) bool { return lo <= v && v <= hi }
	return in(r.MaxShiftMinutes, 60, 960) && in(r.MinRestMinutes, 0, 2880) && in(r.MaxWeeklyMinutes, 60, 10080) &&
		in(r.MaxConsecutiveDays, 1, 31) && in(r.PublishNoticeDays, 0, 60) && r.MaxWeeklyMinutes >= r.MaxShiftMinutes &&
		(r.RegularShiftMinutes == 0 || in(r.RegularShiftMinutes, 60, r.MaxShiftMinutes))
}

type policyHarness struct {
	p     *rules.WorkRulePolicy
	m     *policyModel
	clock time.Time
}

func (h *policyHarness) check(t *rapid.T) {
	s := h.p.Snapshot()
	if s.Version != h.m.version || h.p.Rules() != h.m.rules || !s.UpdatedAt.Equal(h.m.updated) || !s.DefinedAt.Equal(h.m.defined) {
		t.Fatalf("policy %+v, model %+v", s, h.m)
	}
	if _, err := rules.Restore(s); err != nil {
		t.Fatalf("a live policy does not restore: %v", err)
	}
}

func (h *policyHarness) change(t *rapid.T) {
	r := drawRules(t)
	// The clock mostly moves forward and sometimes steps back.
	h.clock = h.clock.Add(time.Duration(rapid.IntRange(-3, 10).Draw(t, "dt")) * time.Minute)
	before := h.p.Snapshot()
	err := h.p.Change(r, h.clock)
	switch {
	case !naiveValid(r):
		if err == nil || errors.Is(err, rules.ErrNoChange) {
			t.Fatalf("Change(%+v) = %v, want a range error", r, err)
		}
	case r == h.m.rules:
		if !errors.Is(err, rules.ErrNoChange) {
			t.Fatalf("Change(same) = %v", err)
		}
	default:
		if err != nil {
			t.Fatalf("Change(%+v) = %v", r, err)
		}
		at := h.clock
		if at.Before(h.m.updated) {
			at = h.m.updated
		}
		h.m.rules, h.m.version, h.m.updated = r, h.m.version+1, at
		h.m.pending = append(h.m.pending, rules.WorkRulePolicyChanged{Site: "WH1", Rules: r, Version: shared.Version(h.m.version), OccurredAt: at})
		return
	}
	if !reflect.DeepEqual(h.p.Snapshot(), before) {
		t.Fatal("a refused change moved the policy")
	}
}

func (h *policyHarness) pull(t *rapid.T) {
	got := h.p.PullEvents()
	if !reflect.DeepEqual(got, h.m.pending) && (len(got) != 0 || len(h.m.pending) != 0) {
		t.Fatalf("PullEvents = %+v, model %+v", got, h.m.pending)
	}
	h.m.pending = nil
}

func TestPropWorkRulePolicyAgainstAModel(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		first := drawRules(t)
		p, err := rules.Define("WH1", first, t0)
		if naiveValid(first) != (err == nil) {
			t.Fatalf("Define(%+v) = %v, naive says valid=%v", first, err, naiveValid(first))
		}
		if err != nil {
			if p != nil {
				t.Fatal("a refused Define returned a policy")
			}
			return
		}
		m := &policyModel{rules: first, version: 1, updated: t0, defined: t0}
		m.pending = append(m.pending, rules.WorkRulePolicyChanged{Site: "WH1", Rules: first, Version: 1, OccurredAt: t0})
		h := &policyHarness{p: p, m: m, clock: t0}
		t.Repeat(map[string]func(*rapid.T){"": h.check, "change": h.change, "pull": h.pull})
	})
}

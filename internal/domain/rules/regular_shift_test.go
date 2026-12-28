package rules_test

import (
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
)

// The regular shift is optional: none is zero, and a value is 60 up to and including the site's longest shift.
func TestTheRegularShiftIsNoneOrBetweenAnHourAndTheLongestShift(t *testing.T) {
	for _, c := range []struct {
		name         string
		max, regular int
		ok           bool
	}{
		{"none", 600, 0, true},
		{"an hour", 600, 60, true},
		{"just under an hour", 600, 59, false},
		{"equal to the longest shift", 600, 600, true},
		{"one minute over the longest shift", 600, 601, false},
		{"the ceiling of the calendar", 960, 960, true},
		{"over the ceiling of the calendar", 960, 961, false},
		{"the shortest longest shift, regular equal", 60, 60, true},
		{"negative", 600, -1, false},
		{"a typical eight hours", 600, 480, true},
	} {
		r := standard()
		r.MaxShiftMinutes, r.RegularShiftMinutes = c.max, c.regular
		err := r.Validate()
		if c.ok != (err == nil) || (!c.ok && (!errors.Is(err, rules.ErrInvalidRegularShiftMinutes) || !errors.Is(err, rules.ErrInvalidRules))) {
			t.Errorf("%s (max %d, regular %d): %v", c.name, c.max, c.regular, err)
		}
	}
}

// A regular shift is judged against the longest shift only when that is valid on its own; both are then reported.
func TestARegularShiftIsJudgedWithTheLongestShiftOnlyWhenThatIsValid(t *testing.T) {
	r := standard()
	r.MaxShiftMinutes, r.RegularShiftMinutes = 5000, 300
	err := r.Validate()
	if !errors.Is(err, rules.ErrInvalidMaxShiftMinutes) || errors.Is(err, rules.ErrInvalidRegularShiftMinutes) {
		t.Errorf("a longest shift out of range, a regular shift inside every range: %v", err)
	}
	r.RegularShiftMinutes = 970
	if err := r.Validate(); !errors.Is(err, rules.ErrInvalidRegularShiftMinutes) {
		t.Errorf("a regular shift over the calendar ceiling is refused whatever the longest shift: %v", err)
	}
	r = standard()
	r.MaxShiftMinutes, r.RegularShiftMinutes, r.MaxConsecutiveDays = 480, 500, 99
	err = r.Validate()
	if !errors.Is(err, rules.ErrInvalidRegularShiftMinutes) || !errors.Is(err, rules.ErrInvalidMaxConsecutiveDays) {
		t.Errorf("both violations are reported: %v", err)
	}
}

func TestTheRegularShiftBoundsArePublishedOnes(t *testing.T) {
	if rules.RegularShiftMinutesMin != 60 {
		t.Fatalf("minimum %d, want 60", rules.RegularShiftMinutesMin)
	}
}

// The regular shift travels with the policy: defined, changed (a change of only it is a change), carried by the event and the snapshot.
func TestTheRegularShiftIsPartOfThePolicyItsChangeItsEventAndItsSnapshot(t *testing.T) {
	r := standard()
	r.RegularShiftMinutes = 480
	p, err := rules.Define("WH1", r, t0)
	if err != nil {
		t.Fatal(err)
	}
	ev := p.PullEvents()[0].(rules.WorkRulePolicyChanged)
	if ev.Rules.RegularShiftMinutes != 480 || p.Snapshot().RegularShiftMinutes != 480 {
		t.Fatalf("event %+v, snapshot %+v", ev, p.Snapshot())
	}
	same := r
	if err := p.Change(same, t0.Add(1)); !errors.Is(err, rules.ErrNoChange) {
		t.Fatalf("the same rules: %v", err)
	}
	r.RegularShiftMinutes = 0
	if err := p.Change(r, t0.Add(2)); err != nil {
		t.Fatalf("clearing only the regular shift is a change: %v", err)
	}
	if got := p.PullEvents()[0].(rules.WorkRulePolicyChanged); got.Rules.RegularShiftMinutes != 0 || got.Version != 2 {
		t.Fatalf("event %+v", got)
	}
	back, err := rules.Restore(p.Snapshot())
	if err != nil || back.Rules() != p.Rules() {
		t.Fatalf("restore %v, %+v", err, back)
	}
	bad := p.Snapshot()
	bad.MaxShiftMinutes, bad.RegularShiftMinutes = 480, 600
	if _, err := rules.Restore(bad); !errors.Is(err, rules.ErrInvalidSnapshot) || !errors.Is(err, rules.ErrInvalidRegularShiftMinutes) {
		t.Fatalf("a snapshot with a regular shift over the longest: %v", err)
	}
}

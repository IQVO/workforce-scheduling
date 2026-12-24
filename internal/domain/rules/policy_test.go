package rules_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The longest shift a policy can name is the calendar ceiling it narrows: if one moves, the other
// must move with it.
func TestTheShiftCeilingIsTheCalendarCeiling(t *testing.T) {
	if rules.MaxShiftMinutesMax != calendar.MaxShiftMinutes {
		t.Fatalf("policy ceiling %d, calendar ceiling %d", rules.MaxShiftMinutesMax, calendar.MaxShiftMinutes)
	}
	if rules.MaxShiftMinutesMin < calendar.MinShiftMinutes {
		t.Fatalf("a policy may name a shift of %d minutes, below the calendar floor %d", rules.MaxShiftMinutesMin, calendar.MinShiftMinutes)
	}
}

func TestBoundsAreThePublishedOnes(t *testing.T) {
	got := [...]int{
		rules.MaxShiftMinutesMin, rules.MaxShiftMinutesMax, rules.MinRestMinutesMin, rules.MinRestMinutesMax,
		rules.MaxWeeklyMinutesMin, rules.MaxWeeklyMinutesMax, rules.MaxConsecutiveDaysMin, rules.MaxConsecutiveDaysMax,
		rules.PublishNoticeDaysMin, rules.PublishNoticeDaysMax,
	}
	if want := [...]int{60, 960, 0, 2880, 60, 10080, 1, 31, 0, 60}; got != want {
		t.Fatalf("bounds %v, want %v", got, want)
	}
}

// Every field at and one past each end of its range, the other four valid.
func TestValidateEveryBound(t *testing.T) {
	cases := []struct {
		name string
		set  func(*rules.Rules, int)
		lo   int
		hi   int
		err  error
	}{
		{"max_shift_minutes", func(r *rules.Rules, v int) { r.MaxShiftMinutes = v }, 60, 960, rules.ErrInvalidMaxShiftMinutes},
		{"min_rest_minutes", func(r *rules.Rules, v int) { r.MinRestMinutes = v }, 0, 2880, rules.ErrInvalidMinRestMinutes},
		{"max_weekly_minutes", func(r *rules.Rules, v int) { r.MaxWeeklyMinutes = v }, 60, 10080, rules.ErrInvalidMaxWeeklyMinutes},
		{"max_consecutive_days", func(r *rules.Rules, v int) { r.MaxConsecutiveDays = v }, 1, 31, rules.ErrInvalidMaxConsecutiveDays},
		{"publish_notice_days", func(r *rules.Rules, v int) { r.PublishNoticeDays = v }, 0, 60, rules.ErrInvalidPublishNoticeDays},
	}
	for _, c := range cases {
		for _, ok := range []int{c.lo, c.hi, (c.lo + c.hi) / 2} {
			r := standard()
			r.MaxShiftMinutes, r.MaxWeeklyMinutes = 60, 10080 // the cross-field rule has its own test
			c.set(&r, ok)
			if c.name == "max_weekly_minutes" {
				r.MaxShiftMinutes = 60
			}
			if err := r.Validate(); err != nil {
				t.Errorf("%s = %d: %v", c.name, ok, err)
			}
		}
		for _, bad := range []int{c.lo - 1, c.hi + 1, -1000, 1 << 40} {
			r := standard()
			r.MaxShiftMinutes, r.MaxWeeklyMinutes = 60, 10080
			c.set(&r, bad)
			err := r.Validate()
			if !errors.Is(err, c.err) {
				t.Errorf("%s = %d: error %v, want %v", c.name, bad, err, c.err)
			}
		}
	}
	// The values just below the two lower bounds that are above zero are refused too.
	r := standard()
	r.MaxShiftMinutes = 59
	if err := r.Validate(); !errors.Is(err, rules.ErrInvalidMaxShiftMinutes) {
		t.Errorf("59 minutes: %v", err)
	}
	r = standard()
	r.MaxWeeklyMinutes = 59
	if err := r.Validate(); !errors.Is(err, rules.ErrInvalidMaxWeeklyMinutes) {
		t.Errorf("59 weekly minutes: %v", err)
	}
}

func TestWeeklyMustHoldTheLongestShift(t *testing.T) {
	for _, c := range []struct {
		shift, weekly int
		ok            bool
	}{
		{600, 600, true}, {600, 601, true}, {600, 599, false}, {960, 960, true}, {960, 959, false}, {60, 60, true}, {61, 60, false},
	} {
		r := standard()
		r.MaxShiftMinutes, r.MaxWeeklyMinutes = c.shift, c.weekly
		err := r.Validate()
		if c.ok != (err == nil) || (!c.ok && !errors.Is(err, rules.ErrWeeklyBelowShift)) {
			t.Errorf("shift %d weekly %d: %v", c.shift, c.weekly, err)
		}
	}
}

// Every violation is reported, and the cross-field rule is judged only when both fields are
// valid on their own.
func TestValidateReportsEveryViolation(t *testing.T) {
	all := rules.Rules{MaxShiftMinutes: 1, MinRestMinutes: -1, MaxWeeklyMinutes: 1, MaxConsecutiveDays: 0, PublishNoticeDays: 61}
	err := all.Validate()
	for _, want := range []error{
		rules.ErrInvalidMaxShiftMinutes, rules.ErrInvalidMinRestMinutes, rules.ErrInvalidMaxWeeklyMinutes,
		rules.ErrInvalidMaxConsecutiveDays, rules.ErrInvalidPublishNoticeDays,
	} {
		if !errors.Is(err, want) {
			t.Errorf("%v not reported in %v", want, err)
		}
	}
	if errors.Is(err, rules.ErrWeeklyBelowShift) {
		t.Errorf("the cross-field rule is judged on values that are out of range: %v", err)
	}
	// Only one of the two is out of range: still no cross-field verdict.
	for _, r := range []rules.Rules{
		{MaxShiftMinutes: 5000, MinRestMinutes: 0, MaxWeeklyMinutes: 100, MaxConsecutiveDays: 1, PublishNoticeDays: 0},
		{MaxShiftMinutes: 600, MinRestMinutes: 0, MaxWeeklyMinutes: 20000, MaxConsecutiveDays: 1, PublishNoticeDays: 0},
		{MaxShiftMinutes: 30, MinRestMinutes: 0, MaxWeeklyMinutes: 20, MaxConsecutiveDays: 1, PublishNoticeDays: 0},
	} {
		if err := r.Validate(); err == nil || errors.Is(err, rules.ErrWeeklyBelowShift) {
			t.Errorf("%+v: %v", r, err)
		}
	}
	// Both valid and crossed, plus another field wrong: both are reported.
	both := rules.Rules{MaxShiftMinutes: 600, MaxWeeklyMinutes: 300, MaxConsecutiveDays: 99}
	if err := both.Validate(); !errors.Is(err, rules.ErrWeeklyBelowShift) || !errors.Is(err, rules.ErrInvalidMaxConsecutiveDays) || errors.Is(err, rules.ErrInvalidMaxShiftMinutes) {
		t.Errorf("%v", err)
	}
	if err := standard().Validate(); err != nil {
		t.Errorf("a standard policy: %v", err)
	}
}

func TestDefineMakesVersionOneAndRaisesTheEvent(t *testing.T) {
	p, err := rules.Define("WH1", standard(), t0)
	if err != nil {
		t.Fatal(err)
	}
	if p.Site() != "WH1" || p.Rules() != standard() || p.Version() != 1 || !p.DefinedAt().Equal(t0) || !p.UpdatedAt().Equal(t0) || p.MaxShiftMinutes() != 600 {
		t.Fatalf("defined policy = %+v", p.Snapshot())
	}
	want := []rules.Event{rules.WorkRulePolicyChanged{Site: "WH1", Rules: standard(), Version: 1, OccurredAt: t0}}
	if got := p.PullEvents(); !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %+v, want %+v", got, want)
	}
	if again := p.PullEvents(); again != nil {
		t.Fatalf("a second PullEvents = %v", again)
	}
	if want[0].EventName() != "WorkRulePolicyChanged" {
		t.Fatal(want[0].EventName())
	}
}

func TestDefineRefusals(t *testing.T) {
	bad := standard()
	bad.MinRestMinutes = 2881
	for _, c := range []struct {
		name string
		site shared.SiteCode
		r    rules.Rules
		now  time.Time
		want error
	}{
		{"blank site", "", standard(), t0, shared.ErrInvalidSiteCode},
		{"control character in the site", "W\x00", standard(), t0, shared.ErrInvalidSiteCode},
		{"zero time", "WH1", standard(), time.Time{}, rules.ErrInvalidInstant},
		{"rules out of range", "WH1", bad, t0, rules.ErrInvalidMinRestMinutes},
	} {
		p, err := rules.Define(c.site, c.r, c.now)
		if p != nil || !errors.Is(err, c.want) {
			t.Errorf("%s: %v, %v", c.name, p, err)
		}
	}
}

func TestChangeReplacesEverythingAndBumpsTheVersion(t *testing.T) {
	p := defined(t)
	p.PullEvents()
	next := rules.Rules{MaxShiftMinutes: 480, MinRestMinutes: 720, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 5, PublishNoticeDays: 7}
	later := t0.Add(36 * time.Hour)
	if err := p.Change(next, later); err != nil {
		t.Fatal(err)
	}
	if p.Rules() != next || p.Version() != 2 || !p.UpdatedAt().Equal(later) || !p.DefinedAt().Equal(t0) {
		t.Fatalf("changed policy = %+v", p.Snapshot())
	}
	want := []rules.Event{rules.WorkRulePolicyChanged{Site: "WH1", Rules: next, Version: 2, OccurredAt: later}}
	if got := p.PullEvents(); !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %+v, want %+v", got, want)
	}
}

// Each of the five values alone is a change.
func TestEachValueAloneIsAChange(t *testing.T) {
	for i, edit := range []func(*rules.Rules){
		func(r *rules.Rules) { r.MaxShiftMinutes-- }, func(r *rules.Rules) { r.MinRestMinutes++ },
		func(r *rules.Rules) { r.MaxWeeklyMinutes++ }, func(r *rules.Rules) { r.MaxConsecutiveDays++ },
		func(r *rules.Rules) { r.PublishNoticeDays++ },
	} {
		p := defined(t)
		p.PullEvents()
		r := standard()
		edit(&r)
		if err := p.Change(r, t0.Add(time.Minute)); err != nil || p.Version() != 2 || len(p.PullEvents()) != 1 {
			t.Errorf("field %d: %v, version %d", i, err, p.Version())
		}
	}
}

func TestChangeRefusalsLeaveTheStateAndRaiseNothing(t *testing.T) {
	bad := standard()
	bad.MaxShiftMinutes = 961
	for _, c := range []struct {
		name string
		r    rules.Rules
		now  time.Time
		want error
	}{
		{"same rules", standard(), t0.Add(time.Hour), rules.ErrNoChange},
		{"zero time", rules.Rules{MaxShiftMinutes: 480, MaxWeeklyMinutes: 2400, MaxConsecutiveDays: 5}, time.Time{}, rules.ErrInvalidInstant},
		{"out of range", bad, t0.Add(time.Hour), rules.ErrInvalidMaxShiftMinutes},
	} {
		p := defined(t)
		p.PullEvents()
		before := p.Snapshot()
		if err := p.Change(c.r, c.now); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
		if !reflect.DeepEqual(p.Snapshot(), before) || p.PullEvents() != nil {
			t.Errorf("%s: a refused change moved the policy or raised an event", c.name)
		}
	}
	// A zero time is judged before the rules, a no-change after them.
	p := defined(t)
	if err := p.Change(bad, time.Time{}); !errors.Is(err, rules.ErrInvalidInstant) {
		t.Errorf("zero time over bad rules: %v", err)
	}
}

// A clock that is behind the last change never moves the policy back in time.
func TestAChangeNeverGoesBackInTime(t *testing.T) {
	p := defined(t)
	p.PullEvents()
	next := standard()
	next.PublishNoticeDays = 1
	if err := p.Change(next, t0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !p.UpdatedAt().Equal(t0) {
		t.Fatalf("updated at %v, want %v", p.UpdatedAt(), t0)
	}
	if ev := p.PullEvents(); len(ev) != 1 || !ev[0].(rules.WorkRulePolicyChanged).OccurredAt.Equal(t0) {
		t.Fatalf("events = %+v", ev)
	}
	if _, err := rules.Restore(p.Snapshot()); err != nil {
		t.Fatalf("the policy does not restore: %v", err)
	}
	// A clock exactly at the last change is accepted as it is.
	again := standard()
	again.PublishNoticeDays = 2
	if err := p.Change(again, t0); err != nil || !p.UpdatedAt().Equal(t0) {
		t.Fatalf("%v %v", err, p.UpdatedAt())
	}
}

func TestEventsAccumulateUntilPulled(t *testing.T) {
	p := defined(t)
	r2, r3 := standard(), standard()
	r2.MaxConsecutiveDays, r3.MaxConsecutiveDays = 5, 4
	if err := p.Change(r2, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := p.Change(r3, t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	evs := p.PullEvents()
	if len(evs) != 3 {
		t.Fatalf("%d events", len(evs))
	}
	for i, ev := range evs {
		if v := ev.(rules.WorkRulePolicyChanged).Version; v != shared.Version(i+1) {
			t.Errorf("event %d has version %d", i, v)
		}
	}
}

// The violations are one typed error: every sentinel is found in it, ErrInvalidRules matches it, and its
// text names every offending field.
func TestViolationsNameEveryOffendingField(t *testing.T) {
	r := rules.Rules{MaxShiftMinutes: 1, MinRestMinutes: 3000, MaxWeeklyMinutes: 60, MaxConsecutiveDays: 6, PublishNoticeDays: 99}
	err := r.Validate()
	var v rules.Violations
	if !errors.As(err, &v) || len(v) != 3 || !errors.Is(err, rules.ErrInvalidRules) {
		t.Fatalf("Validate = %#v", err)
	}
	if want := "max_shift_minutes must be 60..960; min_rest_minutes must be 0..2880; publish_notice_days must be 0..60"; err.Error() != want {
		t.Fatalf("text = %q, want %q", err.Error(), want)
	}
	if errors.Is(rules.ErrNoChange, rules.ErrInvalidRules) || errors.Is(rules.ErrInvalidInstant, rules.ErrInvalidRules) {
		t.Fatal("a refusal that is not about the values matches ErrInvalidRules")
	}
	if rules.Violations(nil).Is(rules.ErrNoChange) || !(rules.Violations{}).Is(rules.ErrInvalidRules) {
		t.Fatal("Violations matches ErrInvalidRules and nothing else")
	}
}

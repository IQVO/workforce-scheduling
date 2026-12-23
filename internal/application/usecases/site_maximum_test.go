package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// A site's work rule policy narrows what the shift commands accept: its longest shift is judged by
// DeclareShift, ScheduleShift, ScheduleRange and RescheduleShift, in the unit of work of the command,
// and nowhere else.

func seqId(n int) string { return memory.SeqId(n).String() }

// setMaximum defines the policy of the site with the longest shift, the weekly cap out of the way.
func (e *env) setMaximum(site string, minutes int) {
	e.t.Helper()
	rs := usecases.NewRulesService(usecases.RulesDeps{Rules: e.store.RulePolicies(), UoW: e.store, Clock: e.clock, Events: e.store})
	cmd := standardRules(site)
	cmd.MaxShiftMinutes, cmd.MaxWeeklyMinutes = minutes, 10080
	if _, _, err := rs.SetWorkRules(context.Background(), cmd); err != nil {
		e.t.Fatal(err)
	}
}

// declareMinutes declares a one-off shift of the given length on 2026-12-21 from 08:00Z.
func (e *env) declareMinutes(code string, minutes int) error {
	start := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	_, err := e.svc.DeclareShift(context.Background(), usecases.DeclareShiftCmd{
		Site: "WH1", Code: code, Date: "2026-12-21",
		Window: usecases.WindowInput{Start: start.Format(time.RFC3339), End: start.Add(time.Duration(minutes) * time.Minute).Format(time.RFC3339)},
	})
	return err
}

func TestDeclareShiftIsJudgedAgainstTheSitePolicy(t *testing.T) {
	for _, c := range []struct {
		name    string
		max     int
		minutes int
		want    error
	}{
		{"exactly the limit", 480, 480, nil},
		{"one minute under", 480, 479, nil},
		{"one minute over", 480, 481, usecases.ErrShiftExceedsSiteMaximum},
		{"far over", 480, 900, usecases.ErrShiftExceedsSiteMaximum},
		{"the smallest limit", 60, 60, nil},
		{"over the smallest limit", 60, 61, usecases.ErrShiftExceedsSiteMaximum},
		{"the largest limit", 960, 960, nil},
		{"the calendar ceiling still holds under the largest limit", 960, 961, calendar.ErrInvalidWindow},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.setMaximum("WH1", c.max)
			before := e.fingerprint()
			err := e.declareMinutes("X", c.minutes)
			if !errors.Is(err, c.want) {
				t.Fatalf("error = %v, want %v", err, c.want)
			}
			if c.want != nil && e.fingerprint() != before {
				t.Fatal("a refused declaration changed the store or the events")
			}
			if c.want == nil && e.fingerprint() == before {
				t.Fatal("an accepted declaration stored nothing")
			}
		})
	}
}

// The detail names the limit, and the length that was asked for.
func TestTheRefusalNamesTheLimit(t *testing.T) {
	e := newEnv(t)
	e.setMaximum("WH1", 480)
	err := e.declareMinutes("X", 495)
	if !errors.Is(err, usecases.ErrShiftExceedsSiteMaximum) {
		t.Fatalf("error = %v", err)
	}
	for _, want := range []string{"480", "495", "max_shift_minutes"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q does not name %s", err, want)
		}
	}
}

// Without a policy only the calendar ceiling applies, and the policy of another site is not this site's.
func TestNoPolicyMeansOnlyTheCalendarCeilingApplies(t *testing.T) {
	e := newEnv(t)
	if err := e.declareMinutes("LONG", 960); err != nil {
		t.Fatalf("no policy: %v", err)
	}
	e.setMaximum("WH2", 60)
	if err := e.declareMinutes("LONGER", 600); err != nil {
		t.Fatalf("another site's policy applied: %v", err)
	}
}

func TestScheduleShiftIsJudgedAgainstTheSitePolicy(t *testing.T) {
	for _, c := range []struct {
		max  int
		want error
	}{
		{480, nil}, {481, nil}, {960, nil}, {479, usecases.ErrShiftExceedsSiteMaximum}, {60, usecases.ErrShiftExceedsSiteMaximum},
	} {
		t.Run(fmt.Sprint(c.max), func(t *testing.T) {
			e := newEnv(t)
			e.define("S1", daySpec()) // 06:00-14:00, 480 minutes
			e.setMaximum("WH1", c.max)
			before := e.fingerprint()
			_, err := e.svc.ScheduleShift(context.Background(), "WH1", "S1", "2026-12-21")
			if !errors.Is(err, c.want) {
				t.Fatalf("error = %v, want %v", err, c.want)
			}
			if c.want != nil && e.fingerprint() != before {
				t.Fatal("a refused schedule changed the store or the events")
			}
		})
	}
}

// A night shift is judged by its real length in the zone of its pattern: the night the clocks go back
// in Lisbon lasts nine hours, the night they go forward seven, whatever the nominal 22:00-06:00 says.
func TestNightShiftsAcrossDaylightSavingAreJudgedByTheirRealLength(t *testing.T) {
	night := usecases.PatternSpec{
		Name: "Night", Zone: "Europe/Lisbon", Weekdays: []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
		Start: "22:00", End: "06:00", CrossesMidnight: true,
	}
	for _, c := range []struct {
		date string
		real int // minutes between 22:00 and 06:00 on the night that starts on date
	}{
		{"2027-03-27", 420}, // clocks go forward at 01:00: seven hours
		{"2027-10-30", 540}, // clocks go back at 02:00: nine hours
		{"2027-06-15", 480}, // an ordinary night
	} {
		for _, delta := range []struct {
			max  int
			want error
		}{
			{c.real, nil}, {c.real + 1, nil}, {c.real - 1, usecases.ErrShiftExceedsSiteMaximum},
		} {
			t.Run(fmt.Sprintf("%s limit %d", c.date, delta.max), func(t *testing.T) {
				e := newEnv(t)
				e.define("NIGHT", night)
				e.setMaximum("WH1", delta.max)
				got, err := e.svc.ScheduleShift(context.Background(), "WH1", "NIGHT", c.date)
				if !errors.Is(err, delta.want) {
					t.Fatalf("error = %v, want %v (real length %d)", err, delta.want, c.real)
				}
				if err == nil {
					s, _ := time.Parse(time.RFC3339, got.Start)
					en, _ := time.Parse(time.RFC3339, got.End)
					if int(en.Sub(s)/time.Minute) != c.real {
						t.Fatalf("the shift lasts %v, the test assumed %d minutes", en.Sub(s), c.real)
					}
				}
			})
		}
	}
}

// A range is judged whole: one night over the limit refuses all of them, and nothing is stored or
// announced. A date that has a shift already is skipped and not judged.
func TestScheduleRangeIsAllOrNothingAgainstTheSitePolicy(t *testing.T) {
	night := usecases.PatternSpec{
		Name: "Night", Zone: "Europe/Lisbon", Weekdays: []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
		Start: "22:00", End: "06:00", CrossesMidnight: true,
	}
	ctx := context.Background()
	e := newEnv(t)
	e.define("NIGHT", night)
	e.setMaximum("WH1", 480) // the night of 2027-10-30 lasts 540 minutes
	before := e.fingerprint()
	_, err := e.svc.ScheduleRange(ctx, "WH1", "NIGHT", "2027-10-28", "2027-11-01")
	if !errors.Is(err, usecases.ErrShiftExceedsSiteMaximum) || !strings.Contains(err.Error(), "2027-10-30") || !strings.Contains(err.Error(), "480") {
		t.Fatalf("error = %v, want the refusal of the 30th naming the limit", err)
	}
	if e.fingerprint() != before {
		t.Fatal("a refused range stored or announced part of itself")
	}
	// The same range one minute short of the limit's need is refused; at the need it is accepted whole.
	e.setMaximum("WH1", 539)
	if _, err := e.svc.ScheduleRange(ctx, "WH1", "NIGHT", "2027-10-28", "2027-11-01"); !errors.Is(err, usecases.ErrShiftExceedsSiteMaximum) {
		t.Fatalf("539: %v", err)
	}
	e.setMaximum("WH1", 540)
	got, err := e.svc.ScheduleRange(ctx, "WH1", "NIGHT", "2027-10-28", "2027-11-01")
	if err != nil || len(got.Created) != 5 {
		t.Fatalf("540: %+v, %v", got, err)
	}
	// With a shift on the long night already, tightening the policy and ranging again skips it.
	e2 := newEnv(t)
	e2.define("NIGHT", night)
	e2.schedule("NIGHT", "2027-10-30")
	e2.setMaximum("WH1", 480)
	got, err = e2.svc.ScheduleRange(ctx, "WH1", "NIGHT", "2027-10-28", "2027-11-01")
	if err != nil || len(got.Created) != 4 || len(got.Skipped) != 1 || got.Skipped[0] != "2027-10-30" {
		t.Fatalf("a taken date is judged instead of skipped: %+v, %v", got, err)
	}
}

func TestRescheduleShiftIsJudgedAgainstTheSitePolicy(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name string
		end  string
		want error
	}{
		{"exactly the limit", "2026-12-21T17:00:00Z", nil}, // 09:00-17:00 is 480
		{"one minute over", "2026-12-21T17:01:00Z", usecases.ErrShiftExceedsSiteMaximum},
		{"one minute under", "2026-12-21T16:59:00Z", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			must(t, e.declareMinutes("X", 420)) // 08:00-15:00
			e.setMaximum("WH1", 480)
			before := e.fingerprint()
			_, err := e.svc.RescheduleShift(ctx, seqId(1), usecases.WindowInput{Start: "2026-12-21T09:00:00Z", End: c.end}, nil)
			if !errors.Is(err, c.want) {
				t.Fatalf("error = %v, want %v", err, c.want)
			}
			if c.want != nil && e.fingerprint() != before {
				t.Fatal("a refused reschedule changed the store or the events")
			}
		})
	}
}

// A tighter policy never invalidates a shift already scheduled: it is left alone, nothing is
// announced, and it can still be cancelled; only a reschedule meets the new limit.
func TestATighterPolicyLeavesScheduledShiftsAlone(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	must(t, e.declareMinutes("LONG", 600))
	e.setMaximum("WH1", 600)
	e.setMaximum("WH1", 480)
	shiftBefore, err := e.svc.GetShift(ctx, seqId(1))
	must(t, err)
	eventsBefore := len(e.store.Appended())
	e.setMaximum("WH1", 60)
	got, err := e.svc.GetShift(ctx, seqId(1))
	if err != nil || !reflect.DeepEqual(got, shiftBefore) || got.Status != "SCHEDULED" || got.Version != 1 {
		t.Fatalf("the shift changed: %+v, %v", got, err)
	}
	if n := len(e.store.Appended()) - eventsBefore; n != 1 { // the policy event of the last set, and no shift event
		t.Fatalf("%d events after tightening, want only the policy's", n)
	}
	if _, err := e.svc.RescheduleShift(ctx, seqId(1), usecases.WindowInput{Start: "2026-12-21T08:00:00Z", End: "2026-12-21T17:00:00Z"}, nil); !errors.Is(err, usecases.ErrShiftExceedsSiteMaximum) {
		t.Fatalf("a reschedule to 540 minutes: %v", err)
	}
	if _, err := e.svc.RescheduleShift(ctx, seqId(1), usecases.WindowInput{Start: "2026-12-21T08:00:00Z", End: "2026-12-21T09:00:00Z"}, nil); err != nil {
		t.Fatalf("a reschedule to 60 minutes: %v", err)
	}
	e2 := newEnv(t)
	must(t, e2.declareMinutes("LONG", 600))
	e2.setMaximum("WH1", 60)
	if v := e2.cancel(seqId(1)); v.Status != "CANCELLED" {
		t.Fatalf("a shift over the new limit cannot be cancelled: %+v", v)
	}
}

// A pattern is not judged when it is defined or redefined: the policy can change after the pattern, and
// the check bites when a shift is scheduled from it.
func TestPatternsAreNotJudgedAgainstThePolicy(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.setMaximum("WH1", 60)
	long := daySpec()
	long.Start, long.End, long.Breaks = "06:00", "18:00", nil
	e.define("LONG", long)
	if _, err := e.svc.RedefinePattern(ctx, usecases.RedefinePatternCmd{Site: "WH1", Code: "LONG", PatternSpec: daySpec()}); err != nil {
		t.Fatalf("a redefinition was judged: %v", err)
	}
	if _, err := e.svc.RedefinePattern(ctx, usecases.RedefinePatternCmd{Site: "WH1", Code: "LONG", PatternSpec: long}); err != nil {
		t.Fatalf("a redefinition was judged: %v", err)
	}
	if _, err := e.svc.ScheduleShift(ctx, "WH1", "LONG", "2026-12-21"); !errors.Is(err, usecases.ErrShiftExceedsSiteMaximum) {
		t.Fatalf("a shift of the long pattern: %v", err)
	}
	if _, err := e.svc.RetirePattern(ctx, "WH1", "LONG"); err != nil {
		t.Fatal(err)
	}
}

// The policy is read, never locked: a repository that cannot lock the policy still serves every command.
func TestThePolicyIsAPlainReadNotALock(t *testing.T) {
	ctx := context.Background()
	fail := map[string]bool{"lock": true}
	e := newEnvWith(t, func(d *usecases.Deps) { d.Rules = brokenRules{RulePolicyRepo: d.Rules, fail: fail} })
	e.setMaximum("WH1", 600)
	e.define("S1", daySpec())
	e.schedule("S1", "2026-12-21")
	if _, err := e.svc.ScheduleRange(ctx, "WH1", "S1", "2026-12-22", "2026-12-23"); err != nil {
		t.Fatal(err)
	}
	must(t, e.declareMinutes("X", 300))
	if _, err := e.svc.RescheduleShift(ctx, seqId(4), usecases.WindowInput{Start: "2026-12-21T09:00:00Z", End: "2026-12-21T12:00:00Z"}, nil); err != nil {
		t.Fatal(err)
	}
}

// A policy that cannot be read fails the command that needed it and changes nothing.
func TestAPolicyReadFailureFailsTheCommandAndChangesNothing(t *testing.T) {
	ctx := context.Background()
	fail := map[string]bool{}
	e := newEnvWith(t, func(d *usecases.Deps) { d.Rules = brokenRules{RulePolicyRepo: d.Rules, fail: fail} })
	e.define("S1", daySpec())
	must(t, e.declareMinutes("X", 300))
	e.schedule("S1", "2026-12-24")
	for name, run := range map[string]func() error{
		"declare":  func() error { return e.declareMinutes("Y", 300) },
		"schedule": func() error { _, err := e.svc.ScheduleShift(ctx, "WH1", "S1", "2026-12-22"); return err },
		"range": func() error {
			_, err := e.svc.ScheduleRange(ctx, "WH1", "S1", "2026-12-22", "2026-12-23")
			return err
		},
		"reschedule": func() error {
			_, err := e.svc.RescheduleShift(ctx, seqId(1), usecases.WindowInput{Start: "2026-12-21T09:00:00Z", End: "2026-12-21T12:00:00Z"}, nil)
			return err
		},
	} {
		before := e.fingerprint()
		fail["get"] = true
		err := run()
		delete(fail, "get")
		if !errors.Is(err, errBoom) {
			t.Errorf("%s: error = %v, want the repository's", name, err)
		}
		if e.fingerprint() != before {
			t.Errorf("%s: a failed read changed the store", name)
		}
	}
	// Cancel and the queries never read the policy.
	fail["get"] = true
	if _, err := e.svc.CancelShift(ctx, seqId(1), "SITE_CLOSED"); err != nil {
		t.Errorf("a cancel read the policy: %v", err)
	}
	if _, err := e.svc.GetShift(ctx, seqId(1)); err != nil {
		t.Errorf("a read of a shift read the policy: %v", err)
	}
}

// A shift is accepted when its length is at most the limit and refused when it is longer, for any
// limit and any length the calendar itself accepts.
func TestPropAShiftIsAcceptedExactlyWhenItFitsTheLimit(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		limit := rapid.IntRange(60, 960).Draw(rt, "limit")
		length := rapid.IntRange(calendar.MinShiftMinutes, calendar.MaxShiftMinutes).Draw(rt, "length")
		e := newEnv(t)
		e.setMaximum("WH1", limit)
		err := e.declareMinutes("X", length)
		switch {
		case length <= limit && err != nil:
			rt.Fatalf("length %d under limit %d refused: %v", length, limit, err)
		case length > limit && !errors.Is(err, usecases.ErrShiftExceedsSiteMaximum):
			rt.Fatalf("length %d over limit %d: error = %v", length, limit, err)
		}
	})
}

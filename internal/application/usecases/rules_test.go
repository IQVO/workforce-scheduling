package usecases_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestSetWorkRulesDefinesThenReplaces(t *testing.T) {
	e := newRulesEnv(t)
	got, created := e.set(standardRules("WH1"))
	want := views.WorkRulesView{
		Site: "WH1", MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2880, MaxConsecutiveDays: 6, PublishNoticeDays: 14,
		Version: 1, DefinedAt: "2026-12-20T12:00:00Z", UpdatedAt: "2026-12-20T12:00:00Z",
	}
	if !created || !reflect.DeepEqual(got, want) {
		t.Fatalf("first set = %+v created=%v\nwant %+v", got, created, want)
	}
	e.clock.Advance(36 * time.Hour)
	next := standardRules("WH1")
	next.MaxShiftMinutes, next.PublishNoticeDays = 480, 7
	got, created = e.set(next)
	want.MaxShiftMinutes, want.PublishNoticeDays, want.Version, want.UpdatedAt = 480, 7, 2, "2026-12-22T00:00:00Z"
	if created || !reflect.DeepEqual(got, want) {
		t.Fatalf("second set = %+v created=%v\nwant %+v", got, created, want)
	}
	stored, err := e.svc.GetWorkRules(context.Background(), "WH1")
	if err != nil || !reflect.DeepEqual(stored, want) {
		t.Fatalf("stored view = %+v, %v", stored, err)
	}
	if e.clock.reads != 2 {
		t.Fatalf("the clock was read %d times for two commands", e.clock.reads)
	}
}

// The first definition and a change are the same event, with the whole policy and the version the
// command produced, stamped with the time of the command.
func TestSetWorkRulesAnnouncesEachEffectiveCommandOnce(t *testing.T) {
	e := newRulesEnv(t)
	e.set(standardRules("WH1"))
	e.clock.Advance(time.Hour)
	next := standardRules("WH1")
	next.MinRestMinutes = 720
	e.set(next)
	e.set(standardRules("WH2"))
	if names := e.store.EventNames(); !reflect.DeepEqual(names, []string{"WorkRulePolicyChanged", "WorkRulePolicyChanged", "WorkRulePolicyChanged"}) {
		t.Fatalf("events = %v", names)
	}
	first, second, other := e.changedEvent(0), e.changedEvent(1), e.changedEvent(2)
	if first.Site != "WH1" || first.Version != 1 || first.Rules != (rules.Rules{MaxShiftMinutes: 600, MinRestMinutes: 660, MaxWeeklyMinutes: 2880, MaxConsecutiveDays: 6, PublishNoticeDays: 14}) || !first.OccurredAt.Equal(t0) {
		t.Fatalf("first event = %+v", first)
	}
	if second.Site != "WH1" || second.Version != 2 || second.Rules.MinRestMinutes != 720 || !second.OccurredAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("second event = %+v", second)
	}
	if other.Site != "WH2" || other.Version != 1 {
		t.Fatalf("third event = %+v", other)
	}
}

func TestSetWorkRulesRefusals(t *testing.T) {
	ctx := context.Background()
	over := standardRules("WH1")
	over.MaxShiftMinutes = 961
	crossed := standardRules("WH1")
	crossed.MaxShiftMinutes, crossed.MaxWeeklyMinutes = 600, 599
	for _, c := range []struct {
		name string
		cmd  usecases.SetWorkRulesCmd
		want error
	}{
		{"blank site", standardRules(""), shared.ErrInvalidSiteCode},
		{"site with a control character", standardRules("W\x00"), shared.ErrInvalidSiteCode},
		{"out of range", over, rules.ErrInvalidMaxShiftMinutes},
		{"weekly below the shift", crossed, rules.ErrWeeklyBelowShift},
		{"no change", standardRules("WH1"), rules.ErrNoChange},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newRulesEnv(t)
			e.set(standardRules("WH1"))
			before := e.fingerprint()
			if _, created, err := e.svc.SetWorkRules(ctx, c.cmd); !errors.Is(err, c.want) || created {
				t.Fatalf("error = %v created=%v, want %v", err, created, c.want)
			}
			if after := e.fingerprint(); after != before {
				t.Fatalf("a refused command changed the store or the events:\n%s", after)
			}
		})
	}
	// An invalid first definition stores and announces nothing either.
	e := newRulesEnv(t)
	if _, _, err := e.svc.SetWorkRules(ctx, over); !errors.Is(err, rules.ErrInvalidMaxShiftMinutes) {
		t.Fatalf("error = %v", err)
	}
	if e.fingerprint() != "[]" {
		t.Fatalf("a refused definition left a trace: %s", e.fingerprint())
	}
}

func TestSetWorkRulesViewInstantsAreUTCWhateverTheClockZone(t *testing.T) {
	zone := time.FixedZone("", 5*3600+1800)
	local := time.Date(2026, 12, 1, 9, 30, 0, 0, zone) // 04:00:00Z
	e := newRulesEnv(t)
	e.clock.Set(local)
	v, _ := e.set(standardRules("WH1"))
	if v.DefinedAt != "2026-12-01T04:00:00Z" || v.UpdatedAt != "2026-12-01T04:00:00Z" {
		t.Fatalf("define view instants = %s %s", v.DefinedAt, v.UpdatedAt)
	}
	e.clock.Set(local.Add(2 * time.Hour))
	next := standardRules("WH1")
	next.PublishNoticeDays = 1
	v, _ = e.set(next)
	if v.DefinedAt != "2026-12-01T04:00:00Z" || v.UpdatedAt != "2026-12-01T06:00:00Z" {
		t.Fatalf("change view instants = %s %s", v.DefinedAt, v.UpdatedAt)
	}
	got, err := e.svc.GetWorkRules(context.Background(), "WH1")
	if err != nil || got.UpdatedAt != "2026-12-01T06:00:00Z" || got.DefinedAt != "2026-12-01T04:00:00Z" {
		t.Fatalf("get view = %+v, %v", got, err)
	}
}

func TestGetWorkRulesMissIsTheRulesMissAndAMiss(t *testing.T) {
	e := newRulesEnv(t)
	_, err := e.svc.GetWorkRules(context.Background(), "WH9")
	if !errors.Is(err, usecases.ErrRulesNotFound) || !errors.Is(err, ports.ErrNotFound) || !strings.Contains(err.Error(), "WH9") {
		t.Fatalf("error = %v", err)
	}
	if _, err := e.svc.GetWorkRules(context.Background(), " "); !errors.Is(err, shared.ErrInvalidSiteCode) {
		t.Fatalf("a blank site: %v", err)
	}
}

func TestListWorkRulesPagesInByteOrder(t *testing.T) {
	e := newRulesEnv(t)
	for _, s := range []string{"b1", "A1", "é1", "Z9", "a1"} {
		e.set(standardRules(s))
	}
	ctx := context.Background()
	var got []string
	cursor := ""
	for range 5 {
		page, err := e.svc.ListWorkRules(ctx, usecases.RulesQuery{Limit: 2, Cursor: cursor})
		must(t, err)
		for _, it := range page.Items {
			got = append(got, it.Site)
		}
		if page.NextCursor == "" {
			break
		}
		if len(page.Items) != 2 {
			t.Fatalf("a page with a next cursor holds %d items", len(page.Items))
		}
		cursor = page.NextCursor
	}
	if want := []string{"A1", "Z9", "a1", "b1", "é1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("paged %v, want %v", got, want)
	}
	// A page that ends exactly at the last row has no next cursor.
	page, err := e.svc.ListWorkRules(ctx, usecases.RulesQuery{Limit: 5})
	if err != nil || len(page.Items) != 5 || page.NextCursor != "" {
		t.Fatalf("full page = %d items, cursor %q, %v", len(page.Items), page.NextCursor, err)
	}
	empty, err := newRulesEnv(t).svc.ListWorkRules(ctx, usecases.RulesQuery{})
	if err != nil || empty.Items == nil || len(empty.Items) != 0 || empty.NextCursor != "" {
		t.Fatalf("empty listing = %+v, %v", empty, err)
	}
}

func TestListWorkRulesRefusesAnInvalidQuery(t *testing.T) {
	e := newRulesEnv(t)
	ctx := context.Background()
	for _, q := range []usecases.RulesQuery{
		{Limit: -1}, {Limit: usecases.MaxListLimit + 1}, {Cursor: "!!"}, {Cursor: "e30"}, {Cursor: "bm90LWpzb24"},
	} {
		if _, err := e.svc.ListWorkRules(ctx, q); !errors.Is(err, usecases.ErrInvalidListQuery) {
			t.Errorf("%+v: error = %v", q, err)
		}
	}
	if _, err := e.svc.ListWorkRules(ctx, usecases.RulesQuery{Limit: usecases.MaxListLimit}); err != nil {
		t.Errorf("the largest page: %v", err)
	}
}

// The default page is DefaultListLimit.
func TestListWorkRulesDefaultLimit(t *testing.T) {
	e := newRulesEnv(t)
	for i := range usecases.DefaultListLimit + 1 {
		e.set(standardRules("S" + strings.Repeat("x", i/26) + string(rune('a'+i%26))))
	}
	page, err := e.svc.ListWorkRules(context.Background(), usecases.RulesQuery{})
	if err != nil || len(page.Items) != usecases.DefaultListLimit || page.NextCursor == "" {
		t.Fatalf("default page = %d items, cursor %q, %v", len(page.Items), page.NextCursor, err)
	}
}

// A repository that fails is an error the command returns as it is, with nothing changed.
func TestRulesRepositoryFailuresAreReturnedAndChangeNothing(t *testing.T) {
	ctx := context.Background()
	changed := standardRules("WH1")
	changed.MaxShiftMinutes = 480
	rows := []struct {
		name string
		fail string
		run  func(e *renv) error
	}{
		{"set (change): lock", "lock", func(e *renv) error { _, _, err := e.svc.SetWorkRules(ctx, changed); return err }},
		{"set (change): save", "save", func(e *renv) error { _, _, err := e.svc.SetWorkRules(ctx, changed); return err }},
		{"set (define): lock", "lock", func(e *renv) error { _, _, err := e.svc.SetWorkRules(ctx, standardRules("WH2")); return err }},
		{"set (define): save", "save", func(e *renv) error { _, _, err := e.svc.SetWorkRules(ctx, standardRules("WH2")); return err }},
		{"get", "get", func(e *renv) error { _, err := e.svc.GetWorkRules(ctx, "WH1"); return err }},
		{"list", "list", func(e *renv) error { _, err := e.svc.ListWorkRules(ctx, usecases.RulesQuery{}); return err }},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			fail := map[string]bool{}
			e := newRulesEnvWith(t, func(d *usecases.RulesDeps) { d.Rules = brokenRules{RulePolicyRepo: d.Rules, fail: fail} })
			e.set(standardRules("WH1"))
			before := e.fingerprint()
			fail[r.fail] = true
			if err := r.run(e); !errors.Is(err, errBoom) {
				t.Fatalf("error = %v, want the repository's error", err)
			}
			delete(fail, r.fail)
			if after := e.fingerprint(); after != before {
				t.Fatalf("a failed command changed the store:\n%s", after)
			}
		})
	}
}

// A sink that fails after a successful save takes the save back with it, define and change alike.
func TestAFailingSinkRollsThePolicyBack(t *testing.T) {
	ctx := context.Background()
	changed := standardRules("WH1")
	changed.MaxShiftMinutes = 480
	for name, cmd := range map[string]usecases.SetWorkRulesCmd{"define": standardRules("WH2"), "change": changed} {
		t.Run(name, func(t *testing.T) {
			sink := &failingSink{}
			e := newRulesEnvWith(t, func(d *usecases.RulesDeps) { sink.EventSink = d.Events; d.Events = sink })
			e.set(standardRules("WH1"))
			before := e.fingerprint()
			calls := sink.calls
			sink.failAt = calls + 1
			if _, _, err := e.svc.SetWorkRules(ctx, cmd); !errors.Is(err, errBoom) {
				t.Fatalf("error = %v", err)
			}
			if after := e.fingerprint(); after != before || sink.calls != calls+1 {
				t.Fatalf("a failed Append left a trace (calls %d):\n%s", sink.calls-calls, after)
			}
		})
	}
}

// A refused command never reaches the sink; an effective one calls it once.
func TestTheRulesSinkIsCalledOnlyForEffectiveCommands(t *testing.T) {
	sink := &failingSink{}
	e := newRulesEnvWith(t, func(d *usecases.RulesDeps) { sink.EventSink = d.Events; d.Events = sink })
	e.set(standardRules("WH1"))
	if _, _, err := e.svc.SetWorkRules(context.Background(), standardRules("WH1")); !errors.Is(err, rules.ErrNoChange) {
		t.Fatal(err)
	}
	if sink.calls != 1 {
		t.Fatalf("the sink was called %d times, want 1", sink.calls)
	}
}

// A first definition that finds the row there after the check (another request committed it) is a
// concurrent update, not an "exists": the caller sent a full replacement and can send it again.
func TestAFirstDefinitionLosingTheRaceIsAConcurrentUpdate(t *testing.T) {
	e := newRulesEnv(t)
	e.set(standardRules("WH1"))
	racy := newRulesEnvWith(t, func(d *usecases.RulesDeps) {
		d.Rules = hidingRules{RulePolicyRepo: e.store.RulePolicies()}
		d.UoW, d.Events = e.store, e.store
	})
	before := e.fingerprint()
	_, created, err := racy.svc.SetWorkRules(context.Background(), standardRules("WH1"))
	if !errors.Is(err, shared.ErrConcurrentUpdate) || errors.Is(err, rules.ErrPolicyExists) || created {
		t.Fatalf("error = %v created=%v, want ErrConcurrentUpdate", err, created)
	}
	if e.fingerprint() != before {
		t.Fatal("the loser changed the store")
	}
}

// A store error other than the expected ones from the save of a first definition passes through.
func TestARulesSaveFailureThatIsNotARaceIsNotRewritten(t *testing.T) {
	e := newRulesEnvWith(t, func(d *usecases.RulesDeps) {
		d.Rules = brokenRules{RulePolicyRepo: d.Rules, fail: map[string]bool{"save": true}}
	})
	if _, _, err := e.svc.SetWorkRules(context.Background(), standardRules("WH1")); !errors.Is(err, errBoom) || errors.Is(err, shared.ErrConcurrentUpdate) {
		t.Fatalf("error = %v", err)
	}
}

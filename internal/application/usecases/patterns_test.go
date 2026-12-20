package usecases_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestDefinePatternStoresItAndAnswersItsView(t *testing.T) {
	e := newEnv(t)
	got := e.define("S1", daySpec())
	want := views.PatternView{
		Site: "WH1", Code: "S1", Name: "Day", Zone: "Europe/Lisbon",
		Weekdays: []string{"MONDAY", "TUESDAY", "WEDNESDAY", "THURSDAY", "FRIDAY"}, Start: "06:00", End: "14:00",
		Breaks: []views.BreakView{{OffsetMinutes: 240, Minutes: 30}}, Status: "ACTIVE", Version: 1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("view = %+v\nwant   %+v", got, want)
	}
	stored, err := e.svc.GetPattern(context.Background(), "WH1", "S1")
	if err != nil || !reflect.DeepEqual(stored, want) {
		t.Fatalf("stored view = %+v, %v", stored, err)
	}
	if n := len(e.store.Appended()); n != 0 {
		t.Fatalf("a pattern raises no event, %d appended", n)
	}
	if e.clock.reads != 1 {
		t.Fatalf("the clock was read %d times, want once", e.clock.reads)
	}
}

func TestDefinePatternRefusals(t *testing.T) {
	define := func(mut func(c *usecases.DefinePatternCmd)) func(e *env) error {
		return func(e *env) error {
			cmd := usecases.DefinePatternCmd{Site: "WH1", Code: "S9", PatternSpec: daySpec()}
			mut(&cmd)
			_, err := e.svc.DefinePattern(context.Background(), cmd)
			return err
		}
	}
	taken := func(e *env) { e.define("S9", daySpec()) }
	runRefusals(t, []refusal{
		{"blank site", nil, define(func(c *usecases.DefinePatternCmd) { c.Site = " " }), shared.ErrInvalidSiteCode},
		{"bad code", nil, define(func(c *usecases.DefinePatternCmd) { c.Code = "-x" }), shared.ErrInvalidShiftCode},
		{"bad start", nil, define(func(c *usecases.DefinePatternCmd) { c.Start = "6:00" }), shared.ErrInvalidTimeOfDay},
		{"bad end", nil, define(func(c *usecases.DefinePatternCmd) { c.End = "24:00" }), shared.ErrInvalidTimeOfDay},
		{"unknown weekday", nil, define(func(c *usecases.DefinePatternCmd) { c.Weekdays = []string{"Monday", "Funday"} }), calendar.ErrInvalidWeekdays},
		{"no weekday", nil, define(func(c *usecases.DefinePatternCmd) { c.Weekdays = nil }), calendar.ErrInvalidWeekdays},
		{"bad zone", nil, define(func(c *usecases.DefinePatternCmd) { c.Zone = "Local" }), calendar.ErrInvalidZone},
		{"blank name", nil, define(func(c *usecases.DefinePatternCmd) { c.Name = "  " }), calendar.ErrInvalidName},
		{"window against the overnight flag", nil, define(func(c *usecases.DefinePatternCmd) { c.CrossesMidnight = true }), calendar.ErrInvalidWindow},
		{"break outside the shift", nil, define(func(c *usecases.DefinePatternCmd) {
			c.Breaks = []usecases.BreakInput{{OffsetMinutes: 470, Minutes: 30}}
		}), calendar.ErrInvalidBreaks},
		{"already defined", taken, define(func(*usecases.DefinePatternCmd) {}), usecases.ErrPatternAlreadyDefined},
		{"already defined and retired", func(e *env) {
			taken(e)
			_, err := e.svc.RetirePattern(context.Background(), "WH1", "S9")
			must(e.t, err)
		}, define(func(*usecases.DefinePatternCmd) {}), usecases.ErrPatternAlreadyDefined},
	})
}

func TestRedefinePattern(t *testing.T) {
	e := newEnv(t)
	e.define("S1", daySpec())
	spec := nightSpec()
	got, err := e.svc.RedefinePattern(context.Background(), usecases.RedefinePatternCmd{Site: "WH1", Code: "S1", PatternSpec: spec})
	must(t, err)
	if got.Version != 2 || got.Name != "Night" || got.Zone != "America/Sao_Paulo" || !got.CrossesMidnight || got.Start != "22:00" || len(got.Weekdays) != 7 || got.Weekdays[0] != "SUNDAY" {
		t.Fatalf("view = %+v", got)
	}
	if len(got.Breaks) != 0 || got.Breaks == nil {
		t.Fatalf("breaks must be an empty list, got %#v", got.Breaks)
	}
	stored, err := e.svc.GetPattern(context.Background(), "WH1", "S1")
	if err != nil || !reflect.DeepEqual(stored, got) {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
}

func TestRedefinePatternRefusals(t *testing.T) {
	redefine := func(code string, mut func(c *usecases.RedefinePatternCmd)) func(e *env) error {
		return func(e *env) error {
			cmd := usecases.RedefinePatternCmd{Site: "WH1", Code: code, PatternSpec: nightSpec()}
			mut(&cmd)
			_, err := e.svc.RedefinePattern(context.Background(), cmd)
			return err
		}
	}
	defined := func(e *env) { e.define("S1", daySpec()) }
	runRefusals(t, []refusal{
		{"missing", nil, redefine("S1", func(*usecases.RedefinePatternCmd) {}), ports.ErrNotFound},
		{"bad site", defined, redefine("S1", func(c *usecases.RedefinePatternCmd) { c.Site = "" }), shared.ErrInvalidSiteCode},
		{"bad code", defined, redefine("a b", func(*usecases.RedefinePatternCmd) {}), shared.ErrInvalidShiftCode},
		{"bad definition", defined, redefine("S1", func(c *usecases.RedefinePatternCmd) { c.Weekdays = []string{"x"} }), calendar.ErrInvalidWeekdays},
		{"invalid window", defined, redefine("S1", func(c *usecases.RedefinePatternCmd) { c.End = "22:00" }), calendar.ErrInvalidWindow},
		{"retired", func(e *env) {
			defined(e)
			_, err := e.svc.RetirePattern(context.Background(), "WH1", "S1")
			must(e.t, err)
		}, redefine("S1", func(*usecases.RedefinePatternCmd) {}), calendar.ErrPatternRetired},
	})
}

func TestRetirePattern(t *testing.T) {
	e := newEnv(t)
	e.define("S1", daySpec())
	got, err := e.svc.RetirePattern(context.Background(), "WH1", "S1")
	must(t, err)
	if got.Status != "RETIRED" || got.Version != 2 {
		t.Fatalf("view = %+v", got)
	}
	if _, err := e.svc.RetirePattern(context.Background(), "WH1", "S1"); !errors.Is(err, calendar.ErrPatternRetired) {
		t.Fatalf("a second retirement: %v", err)
	}
	if stored, _ := e.svc.GetPattern(context.Background(), "WH1", "S1"); stored.Version != 2 {
		t.Fatalf("a refused retirement changed the version: %+v", stored)
	}
	for _, c := range [][2]string{{"", "S1"}, {"WH1", "?"}} {
		if _, err := e.svc.RetirePattern(context.Background(), c[0], c[1]); err == nil {
			t.Fatalf("RetirePattern(%q, %q) must be refused", c[0], c[1])
		}
	}
	if _, err := e.svc.RetirePattern(context.Background(), "WH1", "NOPE"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a missing pattern: %v", err)
	}
}

func TestPatternNotFoundNamesWhatWasAskedFor(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.GetPattern(context.Background(), "WH1", "S9")
	if !errors.Is(err, ports.ErrNotFound) || err.Error() != "shift pattern S9 at site WH1: ports: not found" {
		t.Fatalf("GetPattern = %v", err)
	}
	_, err = e.svc.RetirePattern(context.Background(), "WH1", "S9")
	if err == nil || err.Error() != "shift pattern S9 at site WH1: ports: not found" {
		t.Fatalf("RetirePattern = %v", err)
	}
	if _, err := e.svc.GetPattern(context.Background(), "", "S9"); !errors.Is(err, shared.ErrInvalidSiteCode) {
		t.Fatalf("a blank site: %v", err)
	}
	if _, err := e.svc.GetPattern(context.Background(), "WH1", ""); !errors.Is(err, shared.ErrInvalidShiftCode) {
		t.Fatalf("a blank code: %v", err)
	}
}

func TestListPatterns(t *testing.T) {
	e := newEnv(t)
	got, err := e.svc.ListPatterns(context.Background(), "WH1", true)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("an empty site answers an empty list, got %#v, %v", got, err)
	}
	e.define("S2", daySpec())
	e.define("NIGHT", nightSpec())
	e.define("S1", daySpec())
	_, err = e.svc.RetirePattern(context.Background(), "WH1", "S2")
	must(t, err)
	if got := patternCodes(t, e, true); !reflect.DeepEqual(got, []string{"NIGHT", "S1", "S2"}) {
		t.Fatalf("with retired = %v", got)
	}
	if got := patternCodes(t, e, false); !reflect.DeepEqual(got, []string{"NIGHT", "S1"}) {
		t.Fatalf("without retired = %v", got)
	}
	if _, err := e.svc.ListPatterns(context.Background(), " ", true); !errors.Is(err, shared.ErrInvalidSiteCode) {
		t.Fatalf("a blank site: %v", err)
	}
}

func patternCodes(t *testing.T, e *env, includeRetired bool) []string {
	t.Helper()
	list, err := e.svc.ListPatterns(context.Background(), "WH1", includeRetired)
	must(t, err)
	var out []string
	for _, p := range list {
		out = append(out, p.Code)
	}
	return out
}

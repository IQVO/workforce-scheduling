package usecases_test

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// fenv is the flex offer service over the twin of a roster that is ready: A1 to A4 qualified for PICK at WH1, an open schedule
// nobody is on yet, and the closer wired into the roster, the calendar and the labour plan consumer as the composition wires it.
type fenv struct {
	*senv
	sh     map[string]string
	flex   *usecases.FlexService
	closer *usecases.FlexCloser
	cal    *usecases.Service
}

func newFlexEnv(t *testing.T) *fenv {
	t.Helper()
	var closer *usecases.FlexCloser
	e := newSchedEnvCfg(t, floorConfig(), func(d *usecases.ScheduleDeps) {
		st := d.Events.(*memory.Store)
		closer = &usecases.FlexCloser{Offers: st.FlexOffers(), Events: st}
		d.Flex = closer
	})
	for _, p := range []struct{ id, home string }{{"A1", "WH1"}, {"A2", "WH1"}, {"A3", "WH1"}, {"A4", "WH1"}, {"FOREIGN", "WH2"}} {
		e.person(p.id, p.home)
	}
	for _, id := range []string{"A1", "A2", "A3", "A4"} {
		e.qualify(id, "PICK", "2026-01-01", "")
	}
	e.policy(func(*usecases.SetWorkRulesCmd) {})
	e.open(ref)
	s := e.store
	sh := map[string]string{
		"mon": e.shift("WH1", "MON", "2026-12-28", "08:00", "16:00"), "tue": e.shift("WH1", "TUE", "2026-12-29", "08:00", "16:00"),
		"mon-late": e.shift("WH1", "MONL", "2026-12-28", "15:00", "23:00"),
	}
	f := &fenv{senv: e, sh: sh, closer: closer}
	f.cal = usecases.NewService(usecases.Deps{Patterns: s.Patterns(), Shifts: s.Shifts(), Rules: s.RulePolicies(), UoW: s, Clock: e.clock, Ids: memory.NewSeqIds(), Events: s, Flex: closer})
	f.flex = usecases.NewFlexService(usecases.FlexDeps{
		Offers: s.FlexOffers(), Roster: s.Roster(), Finder: s.FlexSchedules(), Schedules: e.svc, Closer: closer, UoW: s, Clock: e.clock, Ids: memory.NewSeqIds(),
	})
	return f
}

// plan sets the heads the plan requires of PICK on the shift, through the consumer with the closer wired.
func (f *fenv) plan(shift string, heads int, version int64) {
	f.t.Helper()
	f.planPath(shift, "PICK", heads, version)
}

// planPath is plan for a path of the caller's choice.
func (f *fenv) planPath(shift, path string, heads int, version int64) {
	f.t.Helper()
	s := f.store
	rec := &usecases.RecordLabourRequirement{Requirements: s.Requirements(), Consumed: s.ConsumedEvents(), Coverage: s.Coverage(), UoW: s, Clock: f.clock, Events: s, Flex: f.closer}
	req := planFor(shift, path, heads, version)
	req.Key.ShiftId = "SHIFT-" + shift
	_, err := rec.Execute(context.Background(), fmt.Sprintf("evt-%s-%s-%d", shift, path, version), req)
	must(f.t, err)
}

// published puts the associates on the shift for PICK and publishes the roster, once.
func (f *fenv) published(shift string, who ...string) {
	f.t.Helper()
	for _, a := range who {
		_, err := f.assign(ref, a, shift, "PICK")
		must(f.t, err)
	}
	if sc, err := f.svc.GetSchedule(context.Background(), ref); err == nil && sc.Status == "PUBLISHED" {
		return
	}
	_, err := f.publish(ref)
	must(f.t, err)
}

// at is an instant of the test clock plus hours, RFC 3339.
func (f *fenv) at(hours int) string {
	return t0.Add(time.Duration(hours) * time.Hour).Format(time.RFC3339)
}

func (f *fenv) vet(shift string, heads int) usecases.OpenFlexOfferCmd {
	return usecases.OpenFlexOfferCmd{Site: "WH1", ScheduledShiftId: shift, Path: "PICK", Kind: "VET", Heads: heads, OpensAt: f.at(0), ClosesAt: f.at(24), Reason: "UNDERSTAFFED"}
}

func (f *fenv) vto(shift string, heads int) usecases.OpenFlexOfferCmd {
	c := f.vet(shift, heads)
	c.Kind, c.Reason = "VTO", "OVERSTAFFED"
	return c
}

func (f *fenv) open(cmd usecases.OpenFlexOfferCmd) views.FlexOfferView {
	f.t.Helper()
	v, err := f.flex.OpenFlexOffer(context.Background(), cmd)
	must(f.t, err)
	return v
}

func (f *fenv) accept(id, who string) (views.FlexAcceptedView, error) {
	return f.flex.AcceptFlexOffer(context.Background(), id, who)
}

func (f *fenv) mustAccept(id, who string) views.FlexAcceptedView {
	f.t.Helper()
	v, err := f.accept(id, who)
	must(f.t, err)
	return v
}

func (f *fenv) get(id string) views.FlexOfferDetailView {
	f.t.Helper()
	v, err := f.flex.GetFlexOffer(context.Background(), id)
	must(f.t, err)
	return v
}

// flexEvents are the events of the offers appended so far, in order.
func (f *fenv) flexEvents() []flex.Event {
	var out []flex.Event
	for _, ev := range f.store.Appended() {
		switch v := ev.(type) {
		case flex.FlexOfferOpened:
			out = append(out, v)
		case flex.FlexOfferAccepted:
			out = append(out, v)
		case flex.FlexOfferClosed:
			out = append(out, v)
		}
	}
	return out
}

// flexNames are the names of those events.
func (f *fenv) flexNames() []string {
	var out []string
	for _, name := range f.store.EventNames() {
		switch name {
		case "FlexOfferOpened", "FlexOfferAccepted", "FlexOfferClosed":
			out = append(out, name)
		}
	}
	return out
}

func (f *fenv) coverageRow(shift string) coverage.Row { return f.coverageOf(shift, "PICK") }

// fieldNames lists the names of the fields of a struct and of the structs inside it.
func fieldNames(v any) []string {
	var out []string
	var walk func(t reflect.Type)
	walk = func(t reflect.Type) {
		for t.Kind() == reflect.Slice || t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return
		}
		for i := range t.NumField() {
			out = append(out, t.Field(i).Name)
			walk(t.Field(i).Type)
		}
	}
	walk(reflect.TypeOf(v))
	return out
}

func containsFold(s, sub string) bool { return strings.Contains(strings.ToLower(s), sub) }

// planSite is plan for a site of the caller's choice.
func (f *fenv) planSite(site, shift string, heads int) {
	f.t.Helper()
	s := f.store
	rec := &usecases.RecordLabourRequirement{Requirements: s.Requirements(), Consumed: s.ConsumedEvents(), Coverage: s.Coverage(), UoW: s, Clock: f.clock, Events: s, Flex: f.closer}
	req := planFor(shift, "PICK", heads, 1)
	req.Key.Site, req.Key.ShiftId = shared.SiteCode(site), "SHIFT-"+shift
	_, err := rec.Execute(context.Background(), "evt-"+site+"-"+shift, req)
	must(f.t, err)
}

// same fails the test when got is not want: a whole view or a number is compared in one call, so the tests hold no long conditions.
func same[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %+v, want %+v", what, got, want)
	}
}

// sameList fails the test when the two lists differ.
func sameList[T comparable](t *testing.T, what string, got, want []T) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

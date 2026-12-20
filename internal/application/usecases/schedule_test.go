package usecases_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestScheduleShiftFromAPattern(t *testing.T) {
	e := newEnv(t)
	e.define("S1", daySpec())
	got := e.schedule("S1", "2026-12-21")
	want := views.ShiftView{
		Id: memory.SeqId(1).String(), Site: "WH1", Date: "2026-12-21", Code: "S1",
		Start: "2026-12-21T06:00:00Z", End: "2026-12-21T14:00:00Z", Breaks: []views.BreakView{{OffsetMinutes: 240, Minutes: 30}},
		Status: "SCHEDULED", PatternVersion: 1, Version: 1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("view = %+v\nwant   %+v", got, want)
	}
	stored, err := e.svc.GetShift(context.Background(), got.Id)
	if err != nil || !reflect.DeepEqual(stored, want) {
		t.Fatalf("stored view = %+v, %v", stored, err)
	}
	ev := e.scheduled(0)
	if ev.ScheduledShiftId != memory.SeqId(1) || ev.Version != 1 || ev.PatternVersion != 1 || !ev.OccurredAt.Equal(t0) || len(e.store.Appended()) != 1 {
		t.Fatalf("event = %+v, appended %d", ev, len(e.store.Appended()))
	}
}

func TestScheduleShiftKeepsTheOffsetOfTheZone(t *testing.T) {
	e := newEnv(t)
	e.define("NIGHT", nightSpec())
	got := e.schedule("NIGHT", "2026-12-21")
	if got.Start != "2026-12-21T22:00:00-03:00" || got.End != "2026-12-22T06:00:00-03:00" || got.Date != "2026-12-21" {
		t.Fatalf("night shift = %+v", got)
	}
}

func TestScheduleShiftRefusals(t *testing.T) {
	schedule := func(code, date string) func(e *env) error {
		return func(e *env) error {
			_, err := e.svc.ScheduleShift(context.Background(), "WH1", code, date)
			return err
		}
	}
	withDay := func(e *env) { e.define("S1", daySpec()) }
	withShift := func(e *env) { withDay(e); e.schedule("S1", "2026-12-21") }
	runRefusals(t, []refusal{
		{"missing pattern", nil, schedule("S1", "2026-12-21"), ports.ErrNotFound},
		{"retired pattern", func(e *env) {
			withDay(e)
			_, err := e.svc.RetirePattern(context.Background(), "WH1", "S1")
			must(e.t, err)
		}, schedule("S1", "2026-12-21"), calendar.ErrPatternRetired},
		{"pattern does not run on a Saturday", withDay, schedule("S1", "2026-12-26"), calendar.ErrPatternDoesNotRun},
		{"already scheduled", withShift, schedule("S1", "2026-12-21"), calendar.ErrShiftAlreadyScheduled},
		{"a cancelled shift holds its key", func(e *env) {
			withShift(e)
			e.cancel(memory.SeqId(1).String())
		}, schedule("S1", "2026-12-21"), calendar.ErrShiftAlreadyScheduled},
		{"impossible date", withDay, schedule("S1", "2026-02-30"), shared.ErrInvalidLocalDate},
		{"bad code", withDay, schedule("", "2026-12-21"), shared.ErrInvalidShiftCode},
		{"bad site", withDay, func(e *env) error {
			_, err := e.svc.ScheduleShift(context.Background(), " ", "S1", "2026-12-21")
			return err
		}, shared.ErrInvalidSiteCode},
	})
}

func TestScheduleRangeCreatesEveryOccurrenceInOneUnit(t *testing.T) {
	e := newEnv(t)
	e.define("S1", daySpec())
	reads := e.clock.reads
	got, err := e.svc.ScheduleRange(context.Background(), "WH1", "S1", "2026-12-21", "2026-12-27")
	must(t, err)
	var dates []string
	for i, s := range got.Created {
		dates = append(dates, s.Date)
		if s.Id != memory.SeqId(i+1).String() || s.Version != 1 || s.Status != "SCHEDULED" {
			t.Fatalf("created[%d] = %+v", i, s)
		}
	}
	if want := []string{"2026-12-21", "2026-12-22", "2026-12-23", "2026-12-24", "2026-12-25"}; !reflect.DeepEqual(dates, want) {
		t.Fatalf("dates = %v, want %v", dates, want)
	}
	if got.Skipped == nil || len(got.Skipped) != 0 || len(e.store.Appended()) != 5 || e.clock.reads-reads != 1 {
		t.Fatalf("skipped %#v, appended %d, clock reads %d", got.Skipped, len(e.store.Appended()), e.clock.reads-reads)
	}
	for i := range got.Created {
		if ev := e.scheduled(i); !ev.OccurredAt.Equal(t0) || ev.ScheduledShiftId != memory.SeqId(i+1) {
			t.Fatalf("event %d = %+v", i, ev)
		}
	}
}

// A date that has a shift already, cancelled or not, is skipped and mints no id.
func TestScheduleRangeSkipsDatesThatHaveAShift(t *testing.T) {
	e := newEnv(t)
	e.define("S1", daySpec())
	e.schedule("S1", "2026-12-23")
	e.cancel(e.schedule("S1", "2026-12-24").Id)
	minted := e.ids.Minted()
	got, err := e.svc.ScheduleRange(context.Background(), "WH1", "S1", "2026-12-21", "2026-12-25")
	must(t, err)
	if want := []string{"2026-12-23", "2026-12-24"}; !reflect.DeepEqual(got.Skipped, want) {
		t.Fatalf("skipped = %v, want %v", got.Skipped, want)
	}
	if len(got.Created) != 3 || e.ids.Minted() != minted+3 {
		t.Fatalf("created %d, minted %d more ids", len(got.Created), e.ids.Minted()-minted)
	}
	again, err := e.svc.ScheduleRange(context.Background(), "WH1", "S1", "2026-12-21", "2026-12-25")
	must(t, err)
	if len(again.Created) != 0 || len(again.Skipped) != 5 || again.Created == nil {
		t.Fatalf("a repeated range = %+v", again)
	}
}

func TestScheduleRangeWithNoOccurrenceAnswersEmptyLists(t *testing.T) {
	e := newEnv(t)
	e.define("S1", daySpec())
	got, err := e.svc.ScheduleRange(context.Background(), "WH1", "S1", "2026-12-26", "2026-12-27")
	if err != nil || got.Created == nil || got.Skipped == nil || len(got.Created)+len(got.Skipped) != 0 {
		t.Fatalf("got %#v, %v", got, err)
	}
}

// The range cap is 92 days counting both ends.
func TestScheduleRangeCap(t *testing.T) {
	e := newEnv(t)
	e.define("S1", daySpec())
	got, err := e.svc.ScheduleRange(context.Background(), "WH1", "S1", "2026-12-21", "2027-03-22")
	if err != nil || len(got.Created) != 66 {
		t.Fatalf("92 days created %d, %v", len(got.Created), err)
	}
	_, err = e.svc.ScheduleRange(context.Background(), "WH1", "S1", "2026-12-21", "2027-03-23")
	if !errors.Is(err, calendar.ErrInvalidRange) {
		t.Fatalf("93 days: %v", err)
	}
}

func TestScheduleRangeRefusals(t *testing.T) {
	rng := func(code, from, to string) func(e *env) error {
		return func(e *env) error {
			_, err := e.svc.ScheduleRange(context.Background(), "WH1", code, from, to)
			return err
		}
	}
	withDay := func(e *env) { e.define("S1", daySpec()) }
	runRefusals(t, []refusal{
		{"missing pattern", nil, rng("S1", "2026-12-21", "2026-12-22"), ports.ErrNotFound},
		{"retired pattern", func(e *env) {
			withDay(e)
			_, err := e.svc.RetirePattern(context.Background(), "WH1", "S1")
			must(e.t, err)
		}, rng("S1", "2026-12-26", "2026-12-27"), calendar.ErrPatternRetired},
		{"ends before it starts", withDay, rng("S1", "2026-12-22", "2026-12-21"), calendar.ErrInvalidRange},
		{"too long", withDay, rng("S1", "2026-12-21", "2027-04-30"), calendar.ErrInvalidRange},
		{"bad from", withDay, rng("S1", "x", "2026-12-21"), shared.ErrInvalidLocalDate},
		{"bad to", withDay, rng("S1", "2026-12-21", "2026-13-01"), shared.ErrInvalidLocalDate},
		{"bad code", withDay, rng("!", "2026-12-21", "2026-12-22"), shared.ErrInvalidShiftCode},
		{"bad site", withDay, func(e *env) error {
			_, err := e.svc.ScheduleRange(context.Background(), "", "S1", "2026-12-21", "2026-12-22")
			return err
		}, shared.ErrInvalidSiteCode},
		{"one date with no wall clock time saves none of the others", func(e *env) {
			spec := daySpec()
			spec.Zone, spec.Start, spec.End, spec.Weekdays = "Europe/Lisbon", "01:30", "09:30", []string{"Friday", "Saturday", "Sunday"}
			spec.Breaks = nil
			e.define("S1", spec)
		}, rng("S1", "2027-03-26", "2027-03-29"), calendar.ErrInvalidWindow},
	})
}

// A failure after some shifts were saved takes all of them and their events back.
func TestScheduleRangeIsAllOrNothing(t *testing.T) {
	sink := &failingSink{failAt: 3}
	e := newEnvWith(t, func(d *usecases.Deps) { sink.EventSink = d.Events; d.Events = sink })
	e.define("S1", daySpec())
	before := e.fingerprint()
	_, err := e.svc.ScheduleRange(context.Background(), "WH1", "S1", "2026-12-21", "2026-12-25")
	if !errors.Is(err, errBoom) || sink.calls != 3 {
		t.Fatalf("error = %v after %d appends", err, sink.calls)
	}
	if after := e.fingerprint(); after != before {
		t.Fatalf("a failed range left rows behind:\n%s", after)
	}
}

func TestDeclareShiftIsAOneOff(t *testing.T) {
	e := newEnv(t)
	got, err := e.svc.DeclareShift(context.Background(), usecases.DeclareShiftCmd{
		Site: "WH1", Code: "EXTRA", Date: "2026-12-21",
		Window: usecases.WindowInput{Start: "2026-12-21T09:00:00+01:00", End: "2026-12-21T17:00:00+01:00"},
		Breaks: []usecases.BreakInput{{OffsetMinutes: 60, Minutes: 15, Paid: true}},
	})
	must(t, err)
	want := views.ShiftView{
		Id: memory.SeqId(1).String(), Site: "WH1", Date: "2026-12-21", Code: "EXTRA",
		Start: "2026-12-21T09:00:00+01:00", End: "2026-12-21T17:00:00+01:00", Breaks: []views.BreakView{{OffsetMinutes: 60, Minutes: 15, Paid: true}},
		Status: "SCHEDULED", PatternVersion: 0, Version: 1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("view = %+v\nwant   %+v", got, want)
	}
	if ev := e.scheduled(0); ev.PatternVersion != 0 || !ev.OccurredAt.Equal(t0) {
		t.Fatalf("event = %+v", ev)
	}
}

func TestDeclareShiftRefusals(t *testing.T) {
	declare := func(mut func(c *usecases.DeclareShiftCmd)) func(e *env) error {
		return func(e *env) error {
			cmd := usecases.DeclareShiftCmd{
				Site: "WH1", Code: "EXTRA", Date: "2026-12-21",
				Window: usecases.WindowInput{Start: "2026-12-21T09:00:00Z", End: "2026-12-21T17:00:00Z"},
			}
			mut(&cmd)
			_, err := e.svc.DeclareShift(context.Background(), cmd)
			return err
		}
	}
	runRefusals(t, []refusal{
		{"start is not an instant", nil, declare(func(c *usecases.DeclareShiftCmd) { c.Window.Start = "09:00" }), calendar.ErrInvalidWindow},
		{"end is not an instant", nil, declare(func(c *usecases.DeclareShiftCmd) { c.Window.End = "" }), calendar.ErrInvalidWindow},
		{"too short", nil, declare(func(c *usecases.DeclareShiftCmd) { c.Window.End = "2026-12-21T09:10:00Z" }), calendar.ErrInvalidWindow},
		{"starts on another date", nil, declare(func(c *usecases.DeclareShiftCmd) { c.Date = "2026-12-22" }), calendar.ErrInvalidWindow},
		{"bad breaks", nil, declare(func(c *usecases.DeclareShiftCmd) { c.Breaks = []usecases.BreakInput{{OffsetMinutes: 0, Minutes: 2}} }), calendar.ErrInvalidBreaks},
		{"bad date", nil, declare(func(c *usecases.DeclareShiftCmd) { c.Date = "21/12/2026" }), shared.ErrInvalidLocalDate},
		{"bad code", nil, declare(func(c *usecases.DeclareShiftCmd) { c.Code = "a b" }), shared.ErrInvalidShiftCode},
		{"bad site", nil, declare(func(c *usecases.DeclareShiftCmd) { c.Site = "" }), shared.ErrInvalidSiteCode},
		{"natural key taken", func(e *env) {
			must(e.t, declare(func(*usecases.DeclareShiftCmd) {})(e))
		}, declare(func(c *usecases.DeclareShiftCmd) { c.Window.Start = "2026-12-21T10:00:00Z" }), calendar.ErrShiftAlreadyScheduled},
	})
}

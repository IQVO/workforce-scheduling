package usecases_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var shiftId = memory.SeqId(1).String()

// withShift defines the day pattern and schedules 2026-12-21: 06:00Z to 14:00Z with one break.
func withShift(e *env) {
	e.define("S1", daySpec())
	e.schedule("S1", "2026-12-21")
}

func window(start, end string) usecases.WindowInput {
	return usecases.WindowInput{Start: start, End: end}
}

func TestRescheduleShift(t *testing.T) {
	e := newEnv(t)
	withShift(e)
	e.clock.Advance(time.Hour)
	got, err := e.svc.RescheduleShift(context.Background(), shiftId, window("2026-12-21T07:00:00Z", "2026-12-21T15:00:00Z"), nil)
	must(t, err)
	if got.Start != "2026-12-21T07:00:00Z" || got.End != "2026-12-21T15:00:00Z" || got.Version != 2 || len(got.Breaks) != 0 || got.Breaks == nil || got.Status != "SCHEDULED" {
		t.Fatalf("view = %+v", got)
	}
	if n := len(e.store.Appended()); n != 2 {
		t.Fatalf("%d events appended, want 2", n)
	}
	if ev := e.scheduled(1); ev.Version != 2 || !ev.OccurredAt.Equal(t0.Add(time.Hour)) || !ev.Start.Equal(time.Date(2026, 12, 21, 7, 0, 0, 0, time.UTC)) {
		t.Fatalf("event = %+v", ev)
	}
	stored, err := e.svc.GetShift(context.Background(), shiftId)
	if err != nil || stored.Version != 2 || stored.Start != got.Start {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
}

func TestRescheduleShiftRefusals(t *testing.T) {
	reschedule := func(id, start, end string, breaks ...usecases.BreakInput) func(e *env) error {
		return func(e *env) error {
			_, err := e.svc.RescheduleShift(context.Background(), id, window(start, end), breaks)
			return err
		}
	}
	const start, end = "2026-12-21T07:00:00Z", "2026-12-21T15:00:00Z"
	runRefusals(t, []refusal{
		{"missing shift", withShift, reschedule(memory.SeqId(9).String(), start, end), ports.ErrNotFound},
		{"bad id", withShift, reschedule("nope", start, end), shared.ErrInvalidScheduledShiftId},
		{"window is not an instant", withShift, reschedule(shiftId, "7am", end), calendar.ErrInvalidWindow},
		{"cancelled", func(e *env) { withShift(e); e.cancel(shiftId) }, reschedule(shiftId, start, end), calendar.ErrShiftCancelled},
		{"already started", func(e *env) { withShift(e); e.clock.Set(time.Date(2026, 12, 21, 6, 0, 0, 0, time.UTC)) }, reschedule(shiftId, start, end), calendar.ErrShiftStarted},
		{"another day", withShift, reschedule(shiftId, "2026-12-22T07:00:00Z", "2026-12-22T15:00:00Z"), calendar.ErrShiftDateChanged},
		{"nothing changes", withShift, reschedule(shiftId, "2026-12-21T06:00:00Z", "2026-12-21T14:00:00Z", usecases.BreakInput{OffsetMinutes: 240, Minutes: 30}), calendar.ErrNoChange},
		{"too short", withShift, reschedule(shiftId, start, "2026-12-21T07:10:00Z"), calendar.ErrInvalidWindow},
		{"break outside the shift", withShift, reschedule(shiftId, start, end, usecases.BreakInput{OffsetMinutes: 470, Minutes: 30}), calendar.ErrInvalidBreaks},
	})
}

func TestCancelShift(t *testing.T) {
	e := newEnv(t)
	withShift(e)
	e.clock.Advance(time.Hour)
	got, err := e.svc.CancelShift(context.Background(), shiftId, "SITE_CLOSED")
	must(t, err)
	if got.Status != "CANCELLED" || got.CancelReason != "SITE_CLOSED" || got.Version != 2 {
		t.Fatalf("view = %+v", got)
	}
	names := e.store.EventNames()
	if len(names) != 2 || names[1] != "ShiftCancelled" {
		t.Fatalf("events = %v", names)
	}
	ev, ok := e.store.Appended()[1].(calendar.ShiftCancelled)
	if !ok || ev.Reason != "SITE_CLOSED" || ev.Version != 2 || !ev.OccurredAt.Equal(t0.Add(time.Hour)) || ev.ScheduledShiftId != memory.SeqId(1) {
		t.Fatalf("event = %+v", e.store.Appended()[1])
	}
}

// A shift that is under way can still be cancelled; one that has ended cannot.
func TestCancelShiftAroundItsEnd(t *testing.T) {
	e := newEnv(t)
	withShift(e)
	e.clock.Set(time.Date(2026, 12, 21, 13, 59, 0, 0, time.UTC))
	if _, err := e.svc.CancelShift(context.Background(), shiftId, "SITE_CLOSED"); err != nil {
		t.Fatalf("cancelling a shift under way: %v", err)
	}
}

func TestCancelShiftRefusals(t *testing.T) {
	cancel := func(id, reason string) func(e *env) error {
		return func(e *env) error {
			_, err := e.svc.CancelShift(context.Background(), id, reason)
			return err
		}
	}
	runRefusals(t, []refusal{
		{"missing shift", withShift, cancel(memory.SeqId(9).String(), "SITE_CLOSED"), ports.ErrNotFound},
		{"bad id", withShift, cancel("", "SITE_CLOSED"), shared.ErrInvalidScheduledShiftId},
		{"bad reason", withShift, cancel(shiftId, "closed for good"), shared.ErrInvalidReasonCode},
		{"already cancelled", func(e *env) { withShift(e); e.cancel(shiftId) }, cancel(shiftId, "SITE_CLOSED"), calendar.ErrAlreadyCancelled},
		{"already ended", func(e *env) { withShift(e); e.clock.Set(time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)) }, cancel(shiftId, "SITE_CLOSED"), calendar.ErrShiftEnded},
	})
}

func TestShiftNotFoundNamesTheId(t *testing.T) {
	e := newEnv(t)
	want := "scheduled shift " + memory.SeqId(9).String() + ": ports: not found"
	_, err := e.svc.GetShift(context.Background(), memory.SeqId(9).String())
	if !errors.Is(err, ports.ErrNotFound) || err.Error() != want {
		t.Fatalf("GetShift = %v", err)
	}
	_, err = e.svc.CancelShift(context.Background(), memory.SeqId(9).String(), "SITE_CLOSED")
	if err == nil || err.Error() != want {
		t.Fatalf("CancelShift = %v", err)
	}
	if _, err := e.svc.GetShift(context.Background(), "x"); !errors.Is(err, shared.ErrInvalidScheduledShiftId) {
		t.Fatalf("a malformed id: %v", err)
	}
}

// Every command reads the clock once, whatever it does.
func TestEveryCommandReadsTheClockOnce(t *testing.T) {
	e := newEnv(t)
	steps := []func() error{
		func() error {
			_, err := e.svc.DefinePattern(context.Background(), usecases.DefinePatternCmd{Site: "WH1", Code: "S1", PatternSpec: daySpec()})
			return err
		},
		func() error {
			_, err := e.svc.ScheduleShift(context.Background(), "WH1", "S1", "2026-12-21")
			return err
		},
		func() error {
			_, err := e.svc.RescheduleShift(context.Background(), shiftId, window("2026-12-21T07:00:00Z", "2026-12-21T15:00:00Z"), nil)
			return err
		},
		func() error { _, err := e.svc.CancelShift(context.Background(), shiftId, "SITE_CLOSED"); return err },
		func() error { _, err := e.svc.RetirePattern(context.Background(), "WH1", "S1"); return err },
	}
	for i, step := range steps {
		before := e.clock.reads
		must(t, step())
		if got := e.clock.reads - before; got != 1 {
			t.Fatalf("step %d read the clock %d times", i, got)
		}
	}
}

// A save or an append that fails after the aggregate accepted the command leaves nothing behind.
func TestAFailingEventSinkRollsTheCommandBack(t *testing.T) {
	sink := &failingSink{failAt: 2}
	e := newEnvWith(t, func(d *usecases.Deps) { sink.EventSink = d.Events; d.Events = sink })
	withShift(e)
	before := e.fingerprint()
	_, err := e.svc.CancelShift(context.Background(), shiftId, "SITE_CLOSED")
	if !errors.Is(err, errBoom) {
		t.Fatalf("CancelShift = %v", err)
	}
	if after := e.fingerprint(); after != before {
		t.Fatalf("a rolled-back cancel changed the store:\n%s", after)
	}
}

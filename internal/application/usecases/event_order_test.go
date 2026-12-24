package usecases_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// stepLog records the order in which the use cases call the shift repository and the event sink.
type stepLog struct{ steps []string }

func (l *stepLog) add(s string) { l.steps = append(l.steps, s) }

type loggedShifts struct {
	ports.ShiftRepo
	log    *stepLog
	refuse bool
}

func (s loggedShifts) Save(ctx context.Context, sh *calendar.ScheduledShift, v int64) error {
	s.log.add("save")
	if s.refuse {
		return calendar.ErrConcurrentUpdate
	}
	return s.ShiftRepo.Save(ctx, sh, v)
}

type loggedSink struct {
	ports.EventSink
	log *stepLog
}

func (s loggedSink) Append(ctx context.Context, ev ...calendar.Event) error {
	s.log.add("append")
	return s.EventSink.Append(ctx, ev...)
}

// logged returns an env over the same store as e whose shift repository and event sink log their
// calls; refuse makes every shift save fail.
func logged(e *env, refuse bool) (*env, *stepLog) {
	log := &stepLog{}
	d := usecases.Deps{
		Patterns: e.store.Patterns(), Rules: e.store.RulePolicies(), Shifts: loggedShifts{ShiftRepo: e.store.Shifts(), log: log, refuse: refuse},
		UoW: e.store, Clock: e.clock, Ids: e.ids, Events: loggedSink{EventSink: e.store, log: log},
	}
	out := *e
	out.svc = usecases.NewService(d)
	return &out, log
}

// The events of a shift are appended only after its save succeeded: save, append, save, append.
func TestEventsAreAppendedAfterTheSaveSucceeded(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		run  func(e *env) error
		want []string
	}{
		{"cancel", func(e *env) error { _, err := e.svc.CancelShift(ctx, shiftId, "SITE_CLOSED"); return err }, []string{"save", "append"}},
		{"reschedule", func(e *env) error {
			_, err := e.svc.RescheduleShift(ctx, shiftId, window("2026-12-21T07:00:00Z", "2026-12-21T15:00:00Z"), nil)
			return err
		}, []string{"save", "append"}},
		{"schedule", func(e *env) error { _, err := e.svc.ScheduleShift(ctx, "WH1", "S1", "2026-12-22"); return err }, []string{"save", "append"}},
		{"declare", func(e *env) error {
			cmd := usecases.DeclareShiftCmd{Site: "WH1", Code: "X", Date: "2026-12-22", Window: window("2026-12-22T09:00:00Z", "2026-12-22T17:00:00Z")}
			_, err := e.svc.DeclareShift(ctx, cmd)
			return err
		}, []string{"save", "append"}},
		{"range", func(e *env) error {
			_, err := e.svc.ScheduleRange(ctx, "WH1", "S1", "2026-12-22", "2026-12-24")
			return err
		}, []string{"save", "append", "save", "append", "save", "append"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			withShift(e)
			l, log := logged(e, false)
			must(t, c.run(l))
			if !reflect.DeepEqual(log.steps, c.want) {
				t.Fatalf("steps = %v, want %v", log.steps, c.want)
			}
		})
	}
}

// A save the repository refuses is not followed by an append.
func TestARefusedSaveAppendsNothing(t *testing.T) {
	e := newEnv(t)
	withShift(e)
	l, log := logged(e, true)
	if _, err := l.svc.CancelShift(context.Background(), shiftId, "SITE_CLOSED"); err == nil || err.Error() != calendar.ErrConcurrentUpdate.Error() {
		t.Fatalf("err = %v, want the repository's refusal", err)
	}
	if !reflect.DeepEqual(log.steps, []string{"save"}) {
		t.Fatalf("steps = %v, want only the refused save", log.steps)
	}
}

package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// t0 is "now" in the tests: Sunday 2026-12-20 at noon UTC. The 21st (a Monday) is ahead of it.
var t0 = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// countingClock counts how many times the use cases read it. The count is guarded: a test may read the clock from many
// goroutines at once, and reads the count only after they are done.
type countingClock struct {
	*memory.FixedClock
	mu    sync.Mutex
	reads int
}

func (c *countingClock) Now() time.Time {
	c.mu.Lock()
	c.reads++
	c.mu.Unlock()
	return c.FixedClock.Now()
}

type env struct {
	t     *testing.T
	store *memory.Store
	clock *countingClock
	ids   *memory.SeqIds
	svc   *usecases.Service
}

func newEnv(t *testing.T) *env { return newEnvWith(t, func(*usecases.Deps) {}) }

// newEnvWith is newEnv with the ports adjusted: a failing or scripted double around the twin.
func newEnvWith(t *testing.T, adjust func(*usecases.Deps)) *env {
	t.Helper()
	s := memory.NewStore()
	e := &env{t: t, store: s, clock: &countingClock{FixedClock: memory.NewFixedClock(t0)}, ids: memory.NewSeqIds()}
	deps := usecases.Deps{Patterns: s.Patterns(), Shifts: s.Shifts(), Rules: s.RulePolicies(), UoW: s, Clock: e.clock, Ids: e.ids, Events: s}
	adjust(&deps)
	e.svc = usecases.NewService(deps)
	return e
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// daySpec is 06:00-14:00 in Lisbon, Monday to Friday (names in mixed case), one unpaid break.
func daySpec() usecases.PatternSpec {
	return usecases.PatternSpec{
		Name: "Day", Zone: "Europe/Lisbon", Weekdays: []string{"Monday", "tuesday", "WEDNESDAY", "Thursday", "Friday"},
		Start: "06:00", End: "14:00", Breaks: []usecases.BreakInput{{OffsetMinutes: 240, Minutes: 30}},
	}
}

// nightSpec is 22:00-06:00 in Sao Paulo (-03:00), every day.
func nightSpec() usecases.PatternSpec {
	return usecases.PatternSpec{
		Name: "Night", Zone: "America/Sao_Paulo", Weekdays: []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
		Start: "22:00", End: "06:00", CrossesMidnight: true,
	}
}

func (e *env) define(code string, spec usecases.PatternSpec) views.PatternView {
	e.t.Helper()
	v, err := e.svc.DefinePattern(context.Background(), usecases.DefinePatternCmd{Site: "WH1", Code: code, PatternSpec: spec})
	must(e.t, err)
	return v
}

func (e *env) schedule(code, date string) views.ShiftView {
	e.t.Helper()
	v, err := e.svc.ScheduleShift(context.Background(), "WH1", code, date)
	must(e.t, err)
	return v
}

func (e *env) cancel(id string) views.ShiftView {
	e.t.Helper()
	v, err := e.svc.CancelShift(context.Background(), id, "SITE_CLOSED")
	must(e.t, err)
	return v
}

// fingerprint is everything stored and appended: a refused command must leave it as it was.
func (e *env) fingerprint() string {
	e.t.Helper()
	ctx := context.Background()
	patterns, err := e.store.Patterns().ListBySite(ctx, "WH1", true)
	must(e.t, err)
	shifts, err := e.store.Shifts().List(ctx, repository.ShiftFilter{Limit: 10000})
	must(e.t, err)
	out := ""
	for _, p := range patterns {
		out += fmt.Sprintf("%+v\n", p.Snapshot())
	}
	for _, s := range shifts {
		out += fmt.Sprintf("%+v\n", s.Snapshot())
	}
	return out + fmt.Sprint(e.store.EventNames())
}

// refusal is one command that must be refused with a domain sentinel and change nothing.
type refusal struct {
	name  string
	setup func(e *env)
	run   func(e *env) error
	want  error
}

func runRefusals(t *testing.T, rows []refusal) {
	t.Helper()
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			e := newEnv(t)
			if r.setup != nil {
				r.setup(e)
			}
			before := e.fingerprint()
			if err := r.run(e); !errors.Is(err, r.want) {
				t.Fatalf("error = %v, want %v", err, r.want)
			}
			if after := e.fingerprint(); after != before {
				t.Fatalf("a refused command changed the store or the events:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}

// scheduled returns the n-th appended event as a ShiftScheduled.
func (e *env) scheduled(n int) calendar.ShiftScheduled {
	e.t.Helper()
	events := e.store.Appended()
	if n >= len(events) {
		e.t.Fatalf("event %d does not exist, %d appended", n, len(events))
	}
	ev, ok := events[n].(calendar.ShiftScheduled)
	if !ok {
		e.t.Fatalf("event %d is %T, want ShiftScheduled", n, events[n])
	}
	return ev
}

// failingSink fails the failAt-th call of Append (1-based) and records every call.
type failingSink struct {
	ports.EventSink
	failAt, calls int
}

func (f *failingSink) Append(ctx context.Context, events ...calendar.Event) error {
	f.calls++
	if f.calls == f.failAt {
		return errBoom
	}
	return f.EventSink.Append(ctx, events...)
}

var errBoom = errors.New("boom")

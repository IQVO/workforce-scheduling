package repocontract

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// RunUnitOfWorkContract runs the contract of ports.UnitOfWork and ports.EventSink.
func RunUnitOfWorkContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"uow-commit": uowCommit, "uow-rollback": uowRollback, "uow-rollback-after-refused-save": uowRollbackAfterRefusedSave,
		"events-none": eventsNone, "uow-rollback-keeps-earlier-commits": rollbackKeepsEarlierCommits,
		"events-keep-their-order": eventsKeepTheirOrder, "uow-panic-rolls-back": uowPanicRollsBack,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

// saveWithEvents stores the pattern and the shift and appends the shift's events, as a command does.
func saveWithEvents(ctx context.Context, t *testing.T, e Env, p *calendar.ShiftPattern, s *calendar.ScheduledShift) error {
	t.Helper()
	if err := e.Patterns.Save(ctx, p, 0); err != nil {
		return err
	}
	return saveShift(ctx, e, s)
}

func scenario(t *testing.T) (*calendar.ShiftPattern, *calendar.ScheduledShift) {
	t.Helper()
	p := newPattern(t, "S1", definition(t, "Europe/Lisbon", "06:00", "14:00", false))
	return p, fromPattern(t, 1, p, "2026-12-21")
}

// A unit of work that returns nil commits everything it did.
func uowCommit(t *testing.T, e Env) {
	ctx := context.Background()
	p, s := scenario(t)
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error { return saveWithEvents(ctx, t, e, p, s) }))
	if _, err := e.Patterns.Get(ctx, site, p.Code()); err != nil {
		t.Fatalf("the committed pattern: %v", err)
	}
	if _, err := e.Shifts.Get(ctx, s.Id()); err != nil {
		t.Fatalf("the committed shift: %v", err)
	}
	if got := e.Recorded(t); !reflect.DeepEqual(got, []string{"ShiftScheduled"}) {
		t.Fatalf("recorded events = %v", got)
	}
}

// A unit of work that fails leaves no saved row and no event, and returns the error unchanged.
func uowRollback(t *testing.T, e Env) {
	ctx := context.Background()
	p, s := scenario(t)
	boom := errors.New("boom")
	err := e.UoW.Do(ctx, func(ctx context.Context) error {
		must(t, saveWithEvents(ctx, t, e, p, s))
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v, want the error fn returned", err)
	}
	assertNothingKept(t, e, p, s)
}

// A save the repository refuses inside the unit of work takes the rows saved before it down too.
func uowRollbackAfterRefusedSave(t *testing.T, e Env) {
	ctx := context.Background()
	p, s := scenario(t)
	clash := fromPattern(t, 2, p, "2026-12-21")
	err := e.UoW.Do(ctx, func(ctx context.Context) error {
		if err := saveWithEvents(ctx, t, e, p, s); err != nil {
			return err
		}
		return saveShift(ctx, e, clash)
	})
	if !errors.Is(err, calendar.ErrShiftAlreadyScheduled) {
		t.Fatalf("Do = %v, want ErrShiftAlreadyScheduled", err)
	}
	assertNothingKept(t, e, p, s)
}

func saveShift(ctx context.Context, e Env, s *calendar.ScheduledShift) error {
	if err := e.Shifts.Save(ctx, s, 0); err != nil {
		return err
	}
	return e.Events.Append(ctx, s.PullEvents()...)
}

func assertNothingKept(t *testing.T, e Env, p *calendar.ShiftPattern, s *calendar.ScheduledShift) {
	t.Helper()
	ctx := context.Background()
	if _, err := e.Patterns.Get(ctx, site, p.Code()); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a rolled-back pattern must not exist: %v", err)
	}
	if _, err := e.Shifts.Get(ctx, s.Id()); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("a rolled-back shift must not exist: %v", err)
	}
	if got := e.Recorded(t); len(got) != 0 {
		t.Fatalf("a rolled-back unit of work recorded events: %v", got)
	}
}

// Appending no event is not an error and records nothing.
func eventsNone(t *testing.T, e Env) {
	must(t, e.Events.Append(context.Background()))
	if got := e.Recorded(t); len(got) != 0 {
		t.Fatalf("recorded = %v", got)
	}
}

// A unit of work that fails leaves what earlier units committed: the rollback undoes its own rows
// and events only.
func rollbackKeepsEarlierCommits(t *testing.T, e Env) {
	ctx := context.Background()
	p, s := scenario(t)
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error { return saveWithEvents(ctx, t, e, p, s) }))
	later := fromPattern(t, 2, p, "2026-12-22")
	failed := e.UoW.Do(ctx, func(ctx context.Context) error {
		must(t, saveShift(ctx, e, later))
		return errors.New("boom")
	})
	if failed == nil {
		t.Fatal("the failing unit of work reported success")
	}
	if _, err := e.Patterns.Get(ctx, site, p.Code()); err != nil {
		t.Fatalf("a rollback removed an earlier pattern: %v", err)
	}
	if _, err := e.Shifts.Get(ctx, s.Id()); err != nil {
		t.Fatalf("a rollback removed an earlier shift: %v", err)
	}
	if _, err := e.Shifts.Get(ctx, later.Id()); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("the rolled-back shift must not exist: %v", err)
	}
	if got := e.Recorded(t); !reflect.DeepEqual(got, []string{"ShiftScheduled"}) {
		t.Fatalf("recorded after a rollback = %v", got)
	}
}

// Events come back in the order they were appended, within one call and across calls.
func eventsKeepTheirOrder(t *testing.T, e Env) {
	ctx := context.Background()
	_, a := scenario(t)
	must(t, a.Cancel(created, "SITE_CLOSED"))
	b := declared(t, 2, "B", "2026-12-22T08:00:00Z", "2026-12-22T16:00:00Z")
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		must(t, e.Events.Append(ctx, a.PullEvents()...))
		return e.Events.Append(ctx, b.PullEvents()...)
	}))
	want := []string{"ShiftScheduled", "ShiftCancelled", "ShiftScheduled"}
	if got := e.Recorded(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("recorded = %v, want %v", got, want)
	}
}

// A function that panics inside the unit of work rolls it back and the panic goes on to the
// caller; the unit of work stays usable afterwards.
func uowPanicRollsBack(t *testing.T, e Env) {
	ctx := context.Background()
	p, s := scenario(t)
	func() {
		defer func() {
			if r := recover(); r != "boom" {
				t.Fatalf("recovered %v, want the panic of the function to reach the caller", r)
			}
		}()
		_ = e.UoW.Do(ctx, func(ctx context.Context) error {
			must(t, saveWithEvents(ctx, t, e, p, s))
			panic("boom")
		})
	}()
	assertNothingKept(t, e, p, s)
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error { return saveWithEvents(ctx, t, e, p, s) }))
}

package usecases_test

import (
	"context"
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// brokenPatterns fails the operations named in fail with errBoom and forwards the others.
type brokenPatterns struct {
	ports.PatternRepo
	fail map[string]bool
}

func (b brokenPatterns) Save(ctx context.Context, p *calendar.ShiftPattern, v int64) error {
	if b.fail["save"] {
		return errBoom
	}
	return b.PatternRepo.Save(ctx, p, v)
}

func (b brokenPatterns) Get(ctx context.Context, s shared.SiteCode, c shared.ShiftCode) (*calendar.ShiftPattern, error) {
	if b.fail["get"] {
		return nil, errBoom
	}
	return b.PatternRepo.Get(ctx, s, c)
}

func (b brokenPatterns) GetForUpdate(ctx context.Context, s shared.SiteCode, c shared.ShiftCode) (*calendar.ShiftPattern, error) {
	if b.fail["lock"] {
		return nil, errBoom
	}
	return b.PatternRepo.GetForUpdate(ctx, s, c)
}

func (b brokenPatterns) ListBySite(ctx context.Context, s shared.SiteCode, r bool) ([]*calendar.ShiftPattern, error) {
	if b.fail["list"] {
		return nil, errBoom
	}
	return b.PatternRepo.ListBySite(ctx, s, r)
}

type brokenShifts struct {
	ports.ShiftRepo
	fail map[string]bool
}

func (b brokenShifts) Save(ctx context.Context, s *calendar.ScheduledShift, v int64) error {
	if b.fail["save"] {
		return errBoom
	}
	return b.ShiftRepo.Save(ctx, s, v)
}

func (b brokenShifts) Get(ctx context.Context, id shared.ScheduledShiftId) (*calendar.ScheduledShift, error) {
	if b.fail["get"] {
		return nil, errBoom
	}
	return b.ShiftRepo.Get(ctx, id)
}

func (b brokenShifts) GetByNaturalKey(ctx context.Context, s shared.SiteCode, d shared.LocalDate, c shared.ShiftCode) (*calendar.ScheduledShift, error) {
	if b.fail["key"] {
		return nil, errBoom
	}
	return b.ShiftRepo.GetByNaturalKey(ctx, s, d, c)
}

func (b brokenShifts) List(ctx context.Context, f repository.ShiftFilter) ([]*calendar.ScheduledShift, error) {
	if b.fail["list"] {
		return nil, errBoom
	}
	return b.ShiftRepo.List(ctx, f)
}

// brokenEnv is an env whose pattern and shift repositories fail the named operations once armed;
// the fixture is built with working ports, then the failures are switched on.
func brokenEnv(t *testing.T) (*env, map[string]bool, map[string]bool) {
	t.Helper()
	patterns, shifts := map[string]bool{}, map[string]bool{}
	e := newEnvWith(t, func(d *usecases.Deps) {
		d.Patterns = brokenPatterns{PatternRepo: d.Patterns, fail: patterns}
		d.Shifts = brokenShifts{ShiftRepo: d.Shifts, fail: shifts}
	})
	return e, patterns, shifts
}

// A repository that fails is an error the command returns as it is, with nothing changed.
func TestRepositoryFailuresAreReturnedAndChangeNothing(t *testing.T) {
	ctx := context.Background()
	rows := []struct {
		name     string
		patterns string
		shifts   string
		run      func(e *env) error
	}{
		{"define: lock", "lock", "", func(e *env) error {
			_, err := e.svc.DefinePattern(ctx, usecases.DefinePatternCmd{Site: "WH1", Code: "S2", PatternSpec: daySpec()})
			return err
		}},
		{"define: save", "save", "", func(e *env) error {
			_, err := e.svc.DefinePattern(ctx, usecases.DefinePatternCmd{Site: "WH1", Code: "S2", PatternSpec: daySpec()})
			return err
		}},
		{"redefine: lock", "lock", "", func(e *env) error {
			_, err := e.svc.RedefinePattern(ctx, usecases.RedefinePatternCmd{Site: "WH1", Code: "S1", PatternSpec: nightSpec()})
			return err
		}},
		{"retire: save", "save", "", func(e *env) error { _, err := e.svc.RetirePattern(ctx, "WH1", "S1"); return err }},
		{"get pattern", "get", "", func(e *env) error { _, err := e.svc.GetPattern(ctx, "WH1", "S1"); return err }},
		{"list patterns", "list", "", func(e *env) error { _, err := e.svc.ListPatterns(ctx, "WH1", true); return err }},
		{"schedule: pattern lock", "lock", "", func(e *env) error { _, err := e.svc.ScheduleShift(ctx, "WH1", "S1", "2026-12-22"); return err }},
		{"schedule: key lookup", "", "key", func(e *env) error { _, err := e.svc.ScheduleShift(ctx, "WH1", "S1", "2026-12-22"); return err }},
		{"schedule: save", "", "save", func(e *env) error { _, err := e.svc.ScheduleShift(ctx, "WH1", "S1", "2026-12-22"); return err }},
		{"range: pattern lock", "lock", "", func(e *env) error {
			_, err := e.svc.ScheduleRange(ctx, "WH1", "S1", "2026-12-22", "2026-12-23")
			return err
		}},
		{"range: key lookup", "", "key", func(e *env) error {
			_, err := e.svc.ScheduleRange(ctx, "WH1", "S1", "2026-12-22", "2026-12-23")
			return err
		}},
		{"range: save", "", "save", func(e *env) error {
			_, err := e.svc.ScheduleRange(ctx, "WH1", "S1", "2026-12-22", "2026-12-23")
			return err
		}},
		{"reschedule: save", "", "save", func(e *env) error {
			_, err := e.svc.RescheduleShift(ctx, shiftId, window("2026-12-21T07:00:00Z", "2026-12-21T15:00:00Z"), nil)
			return err
		}},
		{"cancel: save", "", "save", func(e *env) error { _, err := e.svc.CancelShift(ctx, shiftId, "SITE_CLOSED"); return err }},
		{"get shift", "", "get", func(e *env) error { _, err := e.svc.GetShift(ctx, shiftId); return err }},
		{"list shifts", "", "list", func(e *env) error { _, err := e.svc.ListShifts(ctx, usecases.ShiftQuery{Site: "WH1"}); return err }},
		{"declare: key lookup", "", "key", func(e *env) error {
			_, err := e.svc.DeclareShift(ctx, usecases.DeclareShiftCmd{Site: "WH1", Code: "X", Date: "2026-12-22", Window: window("2026-12-22T09:00:00Z", "2026-12-22T17:00:00Z")})
			return err
		}},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			e, patterns, shifts := brokenEnv(t)
			withShift(e)
			before := e.fingerprint()
			if r.patterns != "" {
				patterns[r.patterns] = true
			}
			if r.shifts != "" {
				shifts[r.shifts] = true
			}
			if err := r.run(e); !errors.Is(err, errBoom) {
				t.Fatalf("error = %v, want the repository's error", err)
			}
			delete(patterns, r.patterns)
			delete(shifts, r.shifts)
			if after := e.fingerprint(); after != before {
				t.Fatalf("a failed command changed the store:\n%s", after)
			}
		})
	}
}

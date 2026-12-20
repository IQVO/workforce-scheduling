package usecases_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// racingShifts runs race once, right after the first GetForUpdate returned: another writer
// changing the shift between this command's load and its save.
type racingShifts struct {
	ports.ShiftRepo
	race func(ctx context.Context) error
	done bool
}

func (r *racingShifts) GetForUpdate(ctx context.Context, id shared.ScheduledShiftId) (*calendar.ScheduledShift, error) {
	sh, err := r.ShiftRepo.GetForUpdate(ctx, id)
	if err == nil && !r.done {
		r.done = true
		if err := r.race(ctx); err != nil {
			return nil, err
		}
	}
	return sh, err
}

// racingPatterns does the same for the pattern repository, whether or not the pattern exists.
type racingPatterns struct {
	ports.PatternRepo
	race func(ctx context.Context) error
}

func (r *racingPatterns) GetForUpdate(ctx context.Context, site shared.SiteCode, code shared.ShiftCode) (*calendar.ShiftPattern, error) {
	p, err := r.PatternRepo.GetForUpdate(ctx, site, code)
	if raceErr := r.race(ctx); raceErr != nil {
		return nil, raceErr
	}
	return p, err
}

// Two writers load the same shift; the second to save is refused and nothing of it stays.
func TestAShiftChangedBetweenLoadAndSaveIsAConflict(t *testing.T) {
	var inner ports.ShiftRepo
	racing := &racingShifts{}
	e := newEnvWith(t, func(d *usecases.Deps) { inner = d.Shifts; racing.ShiftRepo = d.Shifts; d.Shifts = racing })
	withShift(e)
	racing.race = func(ctx context.Context) error {
		other, err := inner.GetForUpdate(ctx, shared.ScheduledShiftId(shiftId))
		if err != nil {
			return err
		}
		if err := other.Cancel(t0, "SITE_CLOSED"); err != nil {
			return err
		}
		return inner.Save(ctx, other, 1)
	}
	before := e.fingerprint()
	_, err := e.svc.RescheduleShift(context.Background(), shiftId, window("2026-12-21T07:00:00Z", "2026-12-21T15:00:00Z"), nil)
	if !errors.Is(err, calendar.ErrConcurrentUpdate) {
		t.Fatalf("error = %v, want ErrConcurrentUpdate", err)
	}
	if after := e.fingerprint(); after != before {
		t.Fatalf("the refused command left changes behind:\n%s", after)
	}
}

func TestAPatternChangedBetweenLoadAndSaveIsAConflict(t *testing.T) {
	var inner ports.PatternRepo
	racing := &racingPatterns{}
	e := newEnvWith(t, func(d *usecases.Deps) { inner = d.Patterns; racing.PatternRepo = d.Patterns; d.Patterns = racing })
	racing.race = func(context.Context) error { return nil }
	e.define("S1", daySpec())
	racing.race = func(ctx context.Context) error {
		other, err := inner.GetForUpdate(ctx, "WH1", "S1")
		if err != nil {
			return err
		}
		if err := other.Retire(); err != nil {
			return err
		}
		return inner.Save(ctx, other, 1)
	}
	_, err := e.svc.RedefinePattern(context.Background(), usecases.RedefinePatternCmd{Site: "WH1", Code: "S1", PatternSpec: nightSpec()})
	if !errors.Is(err, calendar.ErrConcurrentUpdate) {
		t.Fatalf("error = %v, want ErrConcurrentUpdate", err)
	}
	if stored, _ := e.svc.GetPattern(context.Background(), "WH1", "S1"); stored.Version != 1 || stored.Status != "ACTIVE" {
		t.Fatalf("the refused redefinition left %+v", stored)
	}
}

// Two definitions of one pattern that both saw it missing: the second insert is refused.
func TestTwoDefinitionsOfOnePatternConflict(t *testing.T) {
	var inner ports.PatternRepo
	racing := &racingPatterns{}
	e := newEnvWith(t, func(d *usecases.Deps) { inner = d.Patterns; racing.PatternRepo = d.Patterns; d.Patterns = racing })
	racing.race = func(ctx context.Context) error {
		p, err := calendar.NewShiftPattern("WH1", "S1", calendarDefinition())
		if err != nil {
			return err
		}
		err = inner.Save(ctx, p, 0)
		racing.race = func(context.Context) error { return nil }
		return err
	}
	_, err := e.svc.DefinePattern(context.Background(), usecases.DefinePatternCmd{Site: "WH1", Code: "S1", PatternSpec: daySpec()})
	if !errors.Is(err, calendar.ErrConcurrentUpdate) {
		t.Fatalf("error = %v, want ErrConcurrentUpdate", err)
	}
}

func calendarDefinition() calendar.PatternDefinition {
	return calendar.PatternDefinition{
		Name: "Other", Zone: "UTC", Weekdays: []time.Weekday{time.Monday},
		Start: shared.TimeOfDay{Hour: 6}, End: shared.TimeOfDay{Hour: 14},
	}
}

package usecases

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// DefinePattern defines a new pattern at version 1. A site and code that already have a pattern,
// retired or not, are ErrPatternAlreadyDefined.
func (s *Service) DefinePattern(ctx context.Context, cmd DefinePatternCmd) (views.PatternView, error) {
	site, code, err := patternKey(cmd.Site, cmd.Code)
	if err != nil {
		return views.PatternView{}, err
	}
	def, err := cmd.definition()
	if err != nil {
		return views.PatternView{}, err
	}
	var out views.PatternView
	err = s.inUnit(ctx, func(ctx context.Context, _ time.Time) error {
		if _, err := s.d.Patterns.GetForUpdate(ctx, site, code); err == nil {
			return fmt.Errorf("%w: %s at site %s", ErrPatternAlreadyDefined, code, site)
		} else if !errors.Is(err, ports.ErrNotFound) {
			return err
		}
		p, err := calendar.NewShiftPattern(site, code, def)
		if err != nil {
			return err
		}
		out = toPatternView(p)
		return s.d.Patterns.Save(ctx, p, 0)
	})
	if err != nil {
		return views.PatternView{}, err
	}
	return out, nil
}

// RedefinePattern replaces every definable field of a pattern. Shifts already scheduled from it
// keep what they were built from.
func (s *Service) RedefinePattern(ctx context.Context, cmd RedefinePatternCmd) (views.PatternView, error) {
	site, code, err := patternKey(cmd.Site, cmd.Code)
	if err != nil {
		return views.PatternView{}, err
	}
	def, err := cmd.definition()
	if err != nil {
		return views.PatternView{}, err
	}
	return s.changePattern(ctx, site, code, func(p *calendar.ShiftPattern) error { return p.Redefine(def) })
}

// RetirePattern retires a pattern: it stays readable and produces no new shifts.
func (s *Service) RetirePattern(ctx context.Context, site, code string) (views.PatternView, error) {
	st, c, err := patternKey(site, code)
	if err != nil {
		return views.PatternView{}, err
	}
	return s.changePattern(ctx, st, c, func(p *calendar.ShiftPattern) error { return p.Retire() })
}

// changePattern loads the pattern under lock, applies the change and saves it with the version it
// loaded; a refused change saves nothing.
func (s *Service) changePattern(ctx context.Context, site shared.SiteCode, code shared.ShiftCode, change func(*calendar.ShiftPattern) error) (views.PatternView, error) {
	var out views.PatternView
	err := s.inUnit(ctx, func(ctx context.Context, _ time.Time) error {
		p, err := s.d.Patterns.GetForUpdate(ctx, site, code)
		if err != nil {
			return notFound(err, patternWhat(site, code))
		}
		loaded := int64(p.Version())
		if err := change(p); err != nil {
			return err
		}
		out = toPatternView(p)
		return s.d.Patterns.Save(ctx, p, loaded)
	})
	if err != nil {
		return views.PatternView{}, err
	}
	return out, nil
}

func patternWhat(site shared.SiteCode, code shared.ShiftCode) string {
	return fmt.Sprintf("shift pattern %s at site %s", code, site)
}

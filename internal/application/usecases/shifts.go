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

// ScheduleShift schedules the occurrence of a pattern on a local date (YYYY-MM-DD). A shift on that
// site, date and code that exists already, cancelled or not, is calendar.ErrShiftAlreadyScheduled.
func (s *Service) ScheduleShift(ctx context.Context, site, code, date string) (views.ShiftView, error) {
	st, c, err := patternKey(site, code)
	if err != nil {
		return views.ShiftView{}, err
	}
	d, err := shared.ParseLocalDate(date)
	if err != nil {
		return views.ShiftView{}, err
	}
	return s.create(ctx, st, d, c, func(ctx context.Context, now time.Time) (*calendar.ScheduledShift, error) {
		p, err := s.d.Patterns.GetForUpdate(ctx, st, c)
		if err != nil {
			return nil, notFound(err, patternWhat(st, c))
		}
		return calendar.ScheduleFromPattern(now, s.d.Ids.NewScheduledShiftId(), p, d)
	})
}

// DeclareShift schedules a one-off shift that belongs to no pattern.
func (s *Service) DeclareShift(ctx context.Context, cmd DeclareShiftCmd) (views.ShiftView, error) {
	st, c, err := patternKey(cmd.Site, cmd.Code)
	if err != nil {
		return views.ShiftView{}, err
	}
	d, err := shared.ParseLocalDate(cmd.Date)
	if err != nil {
		return views.ShiftView{}, err
	}
	w, err := cmd.Window.window()
	if err != nil {
		return views.ShiftView{}, err
	}
	return s.create(ctx, st, d, c, func(_ context.Context, now time.Time) (*calendar.ScheduledShift, error) {
		return calendar.DeclareShift(now, s.d.Ids.NewScheduledShiftId(), st, d, c, w, plannedBreaks(cmd.Breaks))
	})
}

// create builds a shift with build in one unit of work, refuses a natural key that is taken and
// saves the new shift with its events.
func (s *Service) create(ctx context.Context, site shared.SiteCode, date shared.LocalDate, code shared.ShiftCode, build func(ctx context.Context, now time.Time) (*calendar.ScheduledShift, error)) (views.ShiftView, error) {
	var out views.ShiftView
	err := s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		sh, err := build(ctx, now)
		if err != nil {
			return err
		}
		if err := s.requireWithinSiteMaximum(ctx, site, sh.Window()); err != nil {
			return err
		}
		if err := s.requireFreeKey(ctx, site, date, code); err != nil {
			return err
		}
		out = toShiftView(sh)
		return s.saveShift(ctx, sh, 0)
	})
	if err != nil {
		return views.ShiftView{}, err
	}
	return out, nil
}

// keyTaken reports whether a shift, cancelled or not, holds the natural key.
func (s *Service) keyTaken(ctx context.Context, site shared.SiteCode, date shared.LocalDate, code shared.ShiftCode) (bool, error) {
	_, err := s.d.Shifts.GetByNaturalKey(ctx, site, date, code)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ports.ErrNotFound):
		return false, nil
	default:
		return false, err
	}
}

func (s *Service) requireFreeKey(ctx context.Context, site shared.SiteCode, date shared.LocalDate, code shared.ShiftCode) error {
	taken, err := s.keyTaken(ctx, site, date, code)
	if err != nil {
		return err
	}
	if taken {
		return fmt.Errorf("%w: %s %s %s", calendar.ErrShiftAlreadyScheduled, site, date, code)
	}
	return nil
}

// ScheduleRange schedules every occurrence of a pattern in the inclusive range of local dates, in
// ONE unit of work: all of them or none. A date that already has a shift on that site and code,
// cancelled or not, is skipped and returned in Skipped. The range spans at most
// calendar.MaxScheduleRangeDays days.
func (s *Service) ScheduleRange(ctx context.Context, site, code, from, to string) (views.RangeView, error) {
	st, c, err := patternKey(site, code)
	if err != nil {
		return views.RangeView{}, err
	}
	first, last, err := parseRange(from, to)
	if err != nil {
		return views.RangeView{}, err
	}
	out := views.RangeView{Created: []views.ShiftView{}, Skipped: []string{}}
	err = s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		out = views.RangeView{Created: []views.ShiftView{}, Skipped: []string{}}
		p, err := s.d.Patterns.GetForUpdate(ctx, st, c)
		if err != nil {
			return notFound(err, patternWhat(st, c))
		}
		if p.Status() == calendar.PatternRetired {
			return calendar.ErrPatternRetired
		}
		dates, err := p.DatesBetween(first, last)
		if err != nil {
			return err
		}
		maximum, err := s.siteMaximumOf(ctx, st)
		if err != nil {
			return err
		}
		for _, d := range dates {
			if err := s.scheduleOnDate(ctx, now, maximum, p, d, &out); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return views.RangeView{}, err
	}
	return out, nil
}

// scheduleOnDate adds the shift of the date to the outcome, or its date to Skipped.
func (s *Service) scheduleOnDate(ctx context.Context, now time.Time, maximum siteMaximum, p *calendar.ShiftPattern, d shared.LocalDate, out *views.RangeView) error {
	taken, err := s.keyTaken(ctx, p.Site(), d, p.Code())
	if err != nil {
		return err
	}
	if taken {
		out.Skipped = append(out.Skipped, d.String())
		return nil
	}
	sh, err := calendar.ScheduleFromPattern(now, s.d.Ids.NewScheduledShiftId(), p, d)
	if err != nil {
		return fmt.Errorf("%s: %w", d, err)
	}
	if err := maximum.admits(sh.Window()); err != nil {
		return fmt.Errorf("%s: %w", d, err)
	}
	if err := s.saveShift(ctx, sh, 0); err != nil {
		return err
	}
	out.Created = append(out.Created, toShiftView(sh))
	return nil
}

// parseRange reads the two dates and refuses a range that ends before it starts or is longer than
// calendar.MaxScheduleRangeDays, before any unit of work starts.
func parseRange(from, to string) (shared.LocalDate, shared.LocalDate, error) {
	first, err := shared.ParseLocalDate(from)
	if err != nil {
		return shared.LocalDate{}, shared.LocalDate{}, err
	}
	last, err := shared.ParseLocalDate(to)
	if err != nil {
		return shared.LocalDate{}, shared.LocalDate{}, err
	}
	if last.Before(first) || first.DaysUntil(last)+1 > calendar.MaxScheduleRangeDays {
		return shared.LocalDate{}, shared.LocalDate{}, calendar.ErrInvalidRange
	}
	return first, last, nil
}

// RescheduleShift gives a shift that has not started a new window and breaks on the same local
// date.
func (s *Service) RescheduleShift(ctx context.Context, id string, window WindowInput, breaks []BreakInput) (views.ShiftView, error) {
	sid, err := shared.NewScheduledShiftId(id)
	if err != nil {
		return views.ShiftView{}, err
	}
	w, err := window.window()
	if err != nil {
		return views.ShiftView{}, err
	}
	return s.changeShift(ctx, sid, func(ctx context.Context, now time.Time, sh *calendar.ScheduledShift) error {
		if err := sh.Reschedule(now, w, plannedBreaks(breaks)); err != nil {
			return err
		}
		if err := s.requireWithinSiteMaximum(ctx, sh.Site(), sh.Window()); err != nil {
			return err
		}
		return s.closeOffersPastTheBound(ctx, now, sh)
	})
}

// CancelShift cancels a shift with a reason code (upper case, 2..40 characters).
func (s *Service) CancelShift(ctx context.Context, id, reason string) (views.ShiftView, error) {
	sid, err := shared.NewScheduledShiftId(id)
	if err != nil {
		return views.ShiftView{}, err
	}
	rc, err := shared.NewReasonCode(reason)
	if err != nil {
		return views.ShiftView{}, err
	}
	return s.changeShift(ctx, sid, func(ctx context.Context, now time.Time, sh *calendar.ScheduledShift) error {
		if err := sh.Cancel(now, rc); err != nil {
			return err
		}
		return s.closeOffersOf(ctx, now, sh)
	})
}

// closeOffersOf closes the open flex offers of the shift that was just cancelled, in the unit of work of the cancellation, after
// the row of the shift is locked and before it is saved (ADR 0019); without a closer there is nothing to close.
func (s *Service) closeOffersOf(ctx context.Context, now time.Time, sh *calendar.ScheduledShift) error {
	if s.d.Flex == nil {
		return nil
	}
	return s.d.Flex.ShiftCancelled(ctx, now, sh.Id())
}

// closeOffersPastTheBound closes the open flex offers of the shift whose window ends after the bound of the shift as it was just
// moved, in the unit of work of the reschedule, after the row of the shift is locked and before it is saved (ADR 0019).
func (s *Service) closeOffersPastTheBound(ctx context.Context, now time.Time, sh *calendar.ScheduledShift) error {
	if s.d.Flex == nil {
		return nil
	}
	w := sh.Window()
	return s.d.Flex.ShiftRescheduled(ctx, now, sh.Id(), w.Start, w.End)
}

// changeShift loads the shift under lock, applies the command and saves it with the version it
// loaded and its events; a refused command saves and appends nothing.
func (s *Service) changeShift(ctx context.Context, id shared.ScheduledShiftId, change func(ctx context.Context, now time.Time, sh *calendar.ScheduledShift) error) (views.ShiftView, error) {
	var out views.ShiftView
	err := s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		sh, err := s.d.Shifts.GetForUpdate(ctx, id)
		if err != nil {
			return notFound(err, "scheduled shift "+id.String())
		}
		loaded := int64(sh.Version())
		if err := change(ctx, now, sh); err != nil {
			return err
		}
		out = toShiftView(sh)
		return s.saveShift(ctx, sh, loaded)
	})
	if err != nil {
		return views.ShiftView{}, err
	}
	return out, nil
}

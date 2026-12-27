package usecases

import (
	"context"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func (s *FlexService) accept(ctx context.Context, now time.Time, id flex.Id, who shared.AssociateId) (views.FlexAcceptedView, error) {
	o, err := s.d.Offers.Get(ctx, id)
	if err != nil {
		return views.FlexAcceptedView{}, flexNotFound(err, id)
	}
	if o.Has(who) {
		return replayed(o, now), nil
	}
	skey, shift, err := s.scheduleOf(ctx, o)
	if err != nil {
		return views.FlexAcceptedView{}, err
	}
	// Rank 2: the schedule row. Whatever is read below is read after it: an acceptance, an assignment or an unassignment of the
	// same shift that was in flight has committed, and the offer is read again.
	sc, err := s.d.Schedules.d.Schedules.GetForUpdate(ctx, skey)
	if err != nil {
		return views.FlexAcceptedView{}, scheduleNotFound(err, skey)
	}
	if sc.Status() != schedule.StatusPublished {
		return views.FlexAcceptedView{}, flex.ErrScheduleNotPublished
	}
	if o, err = s.d.Offers.Get(ctx, id); err != nil {
		return views.FlexAcceptedView{}, flexNotFound(err, id)
	}
	if o.Has(who) {
		return replayed(o, now), nil
	}
	// The aggregate's own judgement of state and window, on a copy, before anything of the roster is touched.
	if err := judge(o, shift, who, now); err != nil {
		return views.FlexAcceptedView{}, err
	}
	if err := s.moveRoster(ctx, now, skey, sc, o, who); err != nil {
		return views.FlexAcceptedView{}, err
	}
	return s.record(ctx, now, o, who)
}

// scheduleOf finds the schedule whose period holds the day of the shift of the offer, and the shift as the calendar has it now.
func (s *FlexService) scheduleOf(ctx context.Context, o *flex.Offer) (schedule.ScheduleKey, flex.Shift, error) {
	shifts, err := s.d.Roster.Shifts(ctx, []shared.ScheduledShiftId{o.Shift()})
	if err != nil {
		return schedule.ScheduleKey{}, flex.Shift{}, err
	}
	fact, ok := shifts[o.Shift()]
	if !ok {
		return schedule.ScheduleKey{}, flex.Shift{}, fmt.Errorf("%w: scheduled shift %s", ports.ErrNotFound, o.Shift())
	}
	key, found, err := s.d.Finder.ScheduleCovering(ctx, o.Site(), fact.Date)
	if err != nil {
		return schedule.ScheduleKey{}, flex.Shift{}, err
	}
	if !found {
		return schedule.ScheduleKey{}, flex.Shift{}, flex.ErrScheduleNotPublished
	}
	return key, flex.Shift{Site: fact.Site, Start: fact.Window.Start, End: fact.Window.End, Cancelled: fact.Cancelled}, nil
}

// judge asks the aggregate whether it would take the head, on a copy, so a refusal is the aggregate's and nothing changed. It
// also holds the acceptance to the bound of the shift as it is now (a VET before the start, a VTO before the end): the reschedule
// that moved the shift closes the offers whose window passes the bound, and this refuses the head if one was missed.
func judge(o *flex.Offer, sh flex.Shift, who shared.AssociateId, now time.Time) error {
	probe, err := flex.Restore(o.Snapshot())
	if err != nil {
		return err
	}
	if _, err = probe.Accept(who, now); err != nil {
		return err
	}
	if !o.WithinShiftBound(sh, now) {
		return flex.ErrOutsideWindow
	}
	return nil
}

// moveRoster makes the roster say what the acceptance says: a VET assigns the associate, a VTO removes the assignment.
func (s *FlexService) moveRoster(ctx context.Context, now time.Time, skey schedule.ScheduleKey, sc *schedule.WorkSchedule, o *flex.Offer, who shared.AssociateId) error {
	a := schedule.Assignment{Associate: who, Shift: o.Shift(), IntendedPath: o.Path()}
	if o.Kind() == flex.KindVET {
		_, err := s.d.Schedules.assignIn(ctx, now, skey, a)
		if s.d.Schedules.Observer != nil {
			s.d.Schedules.Observer.AssociateAssigned(ctx, err)
		}
		return err
	}
	if !scheduledOn(sc, who, o) {
		return flex.ErrNotScheduled
	}
	_, _, err := s.d.Schedules.changeIn(ctx, now, skey, s.d.Schedules.unassignApply(skey, a))
	return err
}

// scheduledOn reports whether the associate holds the assignment the VTO is about: that shift and that intended path.
func scheduledOn(sc *schedule.WorkSchedule, who shared.AssociateId, o *flex.Offer) bool {
	for _, e := range sc.Entries() {
		if e.Associate == who && e.Shift == o.Shift() && e.IntendedPath == o.Path() {
			return true
		}
	}
	return false
}

// record takes the head on the offer, at the last rank: the open offers of the key are locked in one statement (the roster has
// already moved the coverage), the offer is read again as locked, accepts and is saved; then the offers that no longer stand,
// this one among them when its gap is closed, are closed in the same unit.
func (s *FlexService) record(ctx context.Context, now time.Time, read *flex.Offer, who shared.AssociateId) (views.FlexAcceptedView, error) {
	locked, err := s.d.Offers.LockOpen(ctx, []flex.Key{read.Key()})
	if err != nil {
		return views.FlexAcceptedView{}, err
	}
	var o *flex.Offer
	for _, l := range locked {
		if l.Id() == read.Id() {
			o = l
		}
	}
	if o == nil { // it ended between the read and the lock: another unit closed it, and this one rolls back whole
		now2, err := s.d.Offers.Get(ctx, read.Id())
		if err != nil {
			return views.FlexAcceptedView{}, flexNotFound(err, read.Id())
		}
		return views.FlexAcceptedView{}, &flex.TransitionError{State: now2.State()}
	}
	loaded := int64(o.Version())
	if _, err := o.Accept(who, now); err != nil {
		return views.FlexAcceptedView{}, err
	}
	if err := s.d.Offers.Save(ctx, o, loaded); err != nil {
		return views.FlexAcceptedView{}, err
	}
	if err := s.d.Closer.emit(ctx, o); err != nil {
		return views.FlexAcceptedView{}, err
	}
	if err := s.d.Closer.evaluate(ctx, now, locked, false); err != nil {
		return views.FlexAcceptedView{}, err
	}
	return views.FlexAcceptedView{FlexOfferDetailView: toFlexDetail(o, now)}, nil
}

func replayed(o *flex.Offer, now time.Time) views.FlexAcceptedView {
	return views.FlexAcceptedView{FlexOfferDetailView: toFlexDetail(o, now), Replayed: true}
}

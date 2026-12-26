package usecases

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// FlexDeps are the ports a FlexService drives.
type FlexDeps struct {
	Offers ports.FlexOfferRepo
	// Roster is read: the shift an offer is about. Finder finds the roster the shift belongs to. Both are required: a service
	// without them would accept an associate over no roster.
	Roster ports.RosterFacts
	Finder ports.FlexSchedules
	// Schedules is the schedule service an acceptance goes through: the rules of an assignment and of an unassignment are the
	// roster's and are not written twice. It is required.
	Schedules *ScheduleService
	// Closer closes the offers a change of the coverage leaves without support and announces the transitions. It is required.
	Closer *FlexCloser
	UoW    ports.UnitOfWork
	Clock  ports.Clock
	Ids    ports.FlexOfferIds
}

// FlexService holds the use cases of the flex offers: open, accept, close, get and list. A command reads the clock once, runs
// in one unit of work, takes its locks in the order of ADR 0018 and 0019, calls the aggregate, saves it over the version it
// loaded and appends the events it raised in the same unit; a command the aggregate or the roster refuses saves nothing and
// appends nothing.
type FlexService struct{ d FlexDeps }

// NewFlexService returns a FlexService over the ports; it panics without one it cannot do without.
func NewFlexService(d FlexDeps) *FlexService {
	if d.Roster == nil || d.Finder == nil || d.Schedules == nil || d.Closer == nil {
		panic("usecases: FlexDeps needs the roster facts, the schedule finder, the schedule service and the closer: an acceptance is judged by the roster")
	}
	return &FlexService{d: d}
}

// ErrFlexOfferNotFound is the miss of an offer. It is also ports.ErrNotFound (errors.Is is true for both), so the REST edge can
// tell an offer from a shift or a profile.
var ErrFlexOfferNotFound = errors.New("no such flex offer")

type flexMissing struct{ id flex.Id }

func (e flexMissing) Error() string { return "flex offer " + e.id.String() + " was not found" }

// Unwrap lets errors.Is find both sentinels.
func (e flexMissing) Unwrap() []error { return []error{ErrFlexOfferNotFound, ports.ErrNotFound} }

func flexNotFound(err error, id flex.Id) error {
	if errors.Is(err, ports.ErrNotFound) {
		return flexMissing{id: id}
	}
	return err
}

// OpenFlexOfferCmd opens an offer at a site: the scheduled shift and the path, VET or VTO, the heads, the window as two RFC 3339
// instants (whole minutes, the closing excluded) and the reason code of the kind's list.
type OpenFlexOfferCmd struct {
	Site             string
	ScheduledShiftId string
	Path             string
	Kind             string
	Heads            int
	OpensAt          string
	ClosesAt         string
	Reason           string
}

func (c OpenFlexOfferCmd) window() (flex.Window, error) {
	bad := fmt.Errorf("%w: opens_at and closes_at must be RFC 3339 instants", flex.ErrInvalidWindow)
	opens, err := time.Parse(time.RFC3339, c.OpensAt)
	if err != nil {
		return flex.Window{}, bad
	}
	closes, err := time.Parse(time.RFC3339, c.ClosesAt)
	if err != nil {
		return flex.Window{}, bad
	}
	return flex.Window{Opens: opens.UTC(), Closes: closes.UTC()}, nil
}

// OpenFlexOffer opens an offer on a scheduled shift and path. The coverage of the key is read in the same unit of work, with
// its row held in SHARE mode: a VET needs an open gap and a VTO a surplus, and the heads may not exceed either. An open offer
// of the same key whose window is over is closed first (WINDOW_ENDED); one that still stands is flex.ErrOpenOfferExists.
func (s *FlexService) OpenFlexOffer(ctx context.Context, cmd OpenFlexOfferCmd) (views.FlexOfferView, error) {
	site, err := shared.NewSiteCode(cmd.Site)
	if err != nil {
		return views.FlexOfferView{}, err
	}
	shift, err := shared.NewScheduledShiftId(cmd.ScheduledShiftId)
	if err != nil {
		return views.FlexOfferView{}, err
	}
	path, err := shared.NewQualificationName(cmd.Path)
	if err != nil {
		return views.FlexOfferView{}, err
	}
	kind, err := flex.ParseKind(cmd.Kind)
	if err != nil {
		return views.FlexOfferView{}, err
	}
	reason, err := flex.ParseReason(kind, cmd.Reason)
	if err != nil {
		return views.FlexOfferView{}, err
	}
	window, err := cmd.window()
	if err != nil {
		return views.FlexOfferView{}, err
	}
	var out views.FlexOfferView
	err = s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		shifts, err := s.d.Roster.Shifts(ctx, []shared.ScheduledShiftId{shift})
		if err != nil {
			return err
		}
		fact, ok := shifts[shift]
		if !ok {
			return fmt.Errorf("%w: scheduled shift %s", ports.ErrNotFound, shift)
		}
		key := flex.Key{Shift: shift, Path: path}
		// The coverage row first (rank 5), the offers after it (rank 6): a recompute of the row and this opening take turns.
		cov, err := s.d.Offers.ShareCoverage(ctx, key)
		if err != nil {
			return err
		}
		if err := s.closeStale(ctx, now, key, cov, fact.Cancelled); err != nil {
			return err
		}
		o, err := flex.Open(s.d.Ids.NewFlexOfferId(), site, shift, path, kind, cmd.Heads, window, reason,
			flex.Shift{Site: fact.Site, Start: fact.Window.Start, End: fact.Window.End, Cancelled: fact.Cancelled}, cov, now)
		if err != nil {
			return err
		}
		out = toFlexView(o)
		if err := s.d.Offers.Save(ctx, o, 0); err != nil {
			return err
		}
		return s.d.Closer.emit(ctx, o)
	})
	if err != nil {
		return views.FlexOfferView{}, err
	}
	return out, nil
}

// closeStale locks the open offers of the key and closes the ones that no longer stand; one that still stands is
// flex.ErrOpenOfferExists. It runs before a new offer is made, so a window that is over never keeps the key from the next one.
func (s *FlexService) closeStale(ctx context.Context, now time.Time, key flex.Key, cov flex.Coverage, cancelled bool) error {
	open, err := s.d.Offers.LockOpen(ctx, []flex.Key{key})
	if err != nil {
		return err
	}
	var closed []*flex.Offer
	for _, o := range open {
		loaded := int64(o.Version())
		did, err := o.CloseIfStale(cov, cancelled, now)
		if err != nil {
			return err
		}
		if !did {
			return flex.ErrOpenOfferExists
		}
		if err := s.d.Offers.Save(ctx, o, loaded); err != nil {
			return err
		}
		closed = append(closed, o)
	}
	return s.d.Closer.emit(ctx, closed...)
}

// AcceptFlexOffer takes one head of an offer for the associate.
//
// A VET passes exactly the rules of an assignment (the use case of the roster is called, not copied): qualification valid on
// the date for the path, the rest, week and run of days of the site's policy, no double booking, no approved time off at any
// site, the home site. It then IS an assignment of the published schedule, an amendment under the late change rules. A refusal
// is the roster's own, the same slug and status, and leaves the offer as it was.
// A VTO needs the associate to be scheduled on that shift and path; it removes that assignment through the unassignment of the
// roster, recorded as a late change when inside the notice window; an associate who is not scheduled there is flex.ErrNotScheduled.
//
// The locks go in the order of ADR 0018 and 0019: the schedule row, the associate, the coverage rows and the adherence rows
// the roster takes, and then the rows of the offers. A second acceptance of one associate is a replay, whichever way it comes
// (before or after the offer filled or closed): the offer is answered as it stands and nothing changes.
func (s *FlexService) AcceptFlexOffer(ctx context.Context, rawId, rawAssociate string) (out views.FlexAcceptedView, err error) {
	id, err := flex.NewId(rawId)
	if err != nil {
		return views.FlexAcceptedView{}, err
	}
	who, err := shared.NewAssociateId(rawAssociate)
	if err != nil {
		return views.FlexAcceptedView{}, err
	}
	err = s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		var err error
		out, err = s.accept(ctx, now, id, who)
		return err
	})
	if err != nil {
		return views.FlexAcceptedView{}, err
	}
	return out, nil
}

func (s *FlexService) accept(ctx context.Context, now time.Time, id flex.Id, who shared.AssociateId) (views.FlexAcceptedView, error) {
	o, err := s.d.Offers.Get(ctx, id)
	if err != nil {
		return views.FlexAcceptedView{}, flexNotFound(err, id)
	}
	if o.Has(who) {
		return replayed(o), nil
	}
	skey, err := s.scheduleOf(ctx, o)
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
		return replayed(o), nil
	}
	// The aggregate's own judgement of state and window, on a copy, before anything of the roster is touched.
	if err := judge(o, who, now); err != nil {
		return views.FlexAcceptedView{}, err
	}
	if err := s.moveRoster(ctx, now, skey, sc, o, who); err != nil {
		return views.FlexAcceptedView{}, err
	}
	return s.record(ctx, now, o, who)
}

// scheduleOf finds the schedule whose period holds the day of the shift of the offer.
func (s *FlexService) scheduleOf(ctx context.Context, o *flex.Offer) (schedule.ScheduleKey, error) {
	shifts, err := s.d.Roster.Shifts(ctx, []shared.ScheduledShiftId{o.Shift()})
	if err != nil {
		return schedule.ScheduleKey{}, err
	}
	fact, ok := shifts[o.Shift()]
	if !ok {
		return schedule.ScheduleKey{}, fmt.Errorf("%w: scheduled shift %s", ports.ErrNotFound, o.Shift())
	}
	key, found, err := s.d.Finder.ScheduleCovering(ctx, o.Site(), fact.Date)
	if err != nil {
		return schedule.ScheduleKey{}, err
	}
	if !found {
		return schedule.ScheduleKey{}, flex.ErrScheduleNotPublished
	}
	return key, nil
}

// judge asks the aggregate whether it would take the head, on a copy, so a refusal is the aggregate's and nothing changed.
func judge(o *flex.Offer, who shared.AssociateId, now time.Time) error {
	probe, err := flex.Restore(o.Snapshot())
	if err != nil {
		return err
	}
	_, err = probe.Accept(who, now)
	return err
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
	return views.FlexAcceptedView{FlexOfferDetailView: toFlexDetail(o)}, nil
}

func replayed(o *flex.Offer) views.FlexAcceptedView {
	return views.FlexAcceptedView{FlexOfferDetailView: toFlexDetail(o), Replayed: true}
}

// CloseFlexOffer closes an OPEN offer on a planner's decision: WITHDRAWN while the window is open, WINDOW_ENDED once it is
// over. An offer that is FILLED or CLOSED is a flex.TransitionError. It takes the one row of the offer and no other lock.
func (s *FlexService) CloseFlexOffer(ctx context.Context, rawId string) (views.FlexOfferDetailView, error) {
	id, err := flex.NewId(rawId)
	if err != nil {
		return views.FlexOfferDetailView{}, err
	}
	var out views.FlexOfferDetailView
	err = s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		o, err := s.d.Offers.GetForUpdate(ctx, id)
		if err != nil {
			return flexNotFound(err, id)
		}
		loaded := int64(o.Version())
		if err := o.Withdraw(now); err != nil {
			return err
		}
		if err := s.d.Offers.Save(ctx, o, loaded); err != nil {
			return err
		}
		out = toFlexDetail(o)
		return s.d.Closer.emit(ctx, o)
	})
	if err != nil {
		return views.FlexOfferDetailView{}, err
	}
	return out, nil
}

// inUnit reads the clock once and runs fn inside one unit of work with that time.
func (s *FlexService) inUnit(ctx context.Context, fn func(ctx context.Context, now time.Time) error) error {
	now := s.d.Clock.Now()
	return s.d.UoW.Do(ctx, func(ctx context.Context) error { return fn(ctx, now) })
}

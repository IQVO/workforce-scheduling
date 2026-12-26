package usecases

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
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
	p, err := cmd.parse()
	if err != nil {
		return views.FlexOfferView{}, err
	}
	var out views.FlexOfferView
	err = s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		o, err := s.openIn(ctx, now, p)
		if err != nil {
			return err
		}
		out = toFlexView(o, now)
		return nil
	})
	if err != nil {
		return views.FlexOfferView{}, err
	}
	return out, nil
}

// opening is a command whose fields are parsed.
type opening struct {
	site   shared.SiteCode
	shift  shared.ScheduledShiftId
	path   shared.QualificationName
	kind   flex.Kind
	reason flex.Reason
	heads  int
	window flex.Window
}

func (c OpenFlexOfferCmd) parse() (opening, error) {
	var p opening
	var err error
	if p.site, err = shared.NewSiteCode(c.Site); err != nil {
		return p, err
	}
	if p.shift, err = shared.NewScheduledShiftId(c.ScheduledShiftId); err != nil {
		return p, err
	}
	if p.path, err = shared.NewQualificationName(c.Path); err != nil {
		return p, err
	}
	if p.kind, err = flex.ParseKind(c.Kind); err != nil {
		return p, err
	}
	if p.reason, err = flex.ParseReason(p.kind, c.Reason); err != nil {
		return p, err
	}
	p.heads = c.Heads
	p.window, err = c.window()
	return p, err
}

// openIn runs the opening in the unit of work: the row of the shift in SHARE mode first, then what the request says by itself,
// then the coverage row (rank 5) and the offers of the key (rank 6), and last the offer is saved and announced.
func (s *FlexService) openIn(ctx context.Context, now time.Time, p opening) (*flex.Offer, error) {
	// The row of the shift first, in SHARE mode: a cancellation or a reschedule holds it exclusively and closes the offers it can
	// see, so an opening that is judged by the shift as it was before them either commits before they run (and they close it) or
	// runs after them (and sees the shift as they left it).
	fact, ok, err := s.d.Finder.ShareShift(ctx, p.shift)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: scheduled shift %s", ports.ErrNotFound, p.shift)
	}
	// What the request says by itself is judged before anything is done for it: a request that can never be valid is refused as
	// what it is whatever the state of the key, and does not close what it found.
	flexShift := flex.Shift{Site: fact.Site, Start: fact.Window.Start, End: fact.Window.End, Cancelled: fact.Cancelled}
	if _, err := flex.CheckOpening(p.site, p.shift, p.path, p.kind, p.heads, p.window, p.reason, flexShift, now); err != nil {
		return nil, err
	}
	key := flex.Key{Shift: p.shift, Path: p.path}
	cov, err := s.d.Offers.ShareCoverage(ctx, key)
	if err != nil {
		return nil, err
	}
	if err := s.closeStale(ctx, now, key, cov, fact.Cancelled); err != nil {
		return nil, err
	}
	o, err := flex.Open(s.d.Ids.NewFlexOfferId(), p.site, p.shift, p.path, p.kind, p.heads, p.window, p.reason, flexShift, cov, now)
	if err != nil {
		return nil, err
	}
	if err := s.d.Offers.Save(ctx, o, 0); err != nil {
		return nil, err
	}
	return o, s.d.Closer.emit(ctx, o)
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
		out = toFlexDetail(o, now)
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

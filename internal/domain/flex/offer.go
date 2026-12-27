package flex

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Acceptance is a fact of an offer: the associate who took a head and when. It is never changed or removed.
type Acceptance struct {
	Associate shared.AssociateId
	At        time.Time
}

// Offer is a FlexOffer. Its identity is the id. The legal transitions are OPEN to FILLED (the last head is accepted) and OPEN
// to CLOSED; nothing leaves FILLED or CLOSED. Every transition bumps the version by one and raises one event: an opening
// FlexOfferOpened, an accepted head FlexOfferAccepted, an end FlexOfferClosed; the acceptance of the last head is two
// transitions, the head and then the fill. A refused command changes nothing and raises nothing.
type Offer struct {
	id          Id
	site        shared.SiteCode
	shift       shared.ScheduledShiftId
	path        shared.QualificationName
	kind        Kind
	heads       int
	window      Window
	reason      Reason
	state       State
	closeReason CloseReason
	version     shared.Version
	openedAt    time.Time
	closedAt    time.Time
	updatedAt   time.Time
	acceptances []Acceptance
	events      []Event
}

// Open creates an offer at version 1 in the state OPEN and raises FlexOfferOpened. The shift and the coverage are the facts
// it is judged by, read by the caller in the same unit of work: the shift must be of the site and not cancelled, the window
// must end after now and by the start of the shift (VET) or by its end (VTO), a VET needs an open gap and a VTO a surplus, and
// the heads may not exceed the gap or the surplus.
func Open(id Id, site shared.SiteCode, shift shared.ScheduledShiftId, path shared.QualificationName, kind Kind, heads int, w Window, reason Reason, sh Shift, cov Coverage, now time.Time) (*Offer, error) {
	if !id.Valid() {
		return nil, ErrInvalidId
	}
	w, err := CheckOpening(site, shift, path, kind, heads, w, reason, sh, now)
	if err != nil {
		return nil, err
	}
	if err := checkCap(kind, heads, cov); err != nil {
		return nil, err
	}
	o := &Offer{
		id: id, site: site, shift: shift, path: path, kind: kind, heads: heads, window: w, reason: reason, state: StateOpen, version: 1,
		openedAt: now, updatedAt: now,
	}
	o.events = append(o.events, FlexOfferOpened{o.header(now)})
	return o, nil
}

// CheckOpening judges what a request says by itself, with no coverage: the shape, the window against now and the shift, the
// site and the shift not cancelled. A request it refuses can never be valid whatever the state of the key, so the caller asks it
// before anything else is done for the opening. It returns the window in UTC.
func CheckOpening(site shared.SiteCode, shift shared.ScheduledShiftId, path shared.QualificationName, kind Kind, heads int, w Window, reason Reason, sh Shift, now time.Time) (Window, error) {
	if err := checkShape(site, shift, path, kind, heads, reason, now); err != nil {
		return Window{}, err
	}
	w = Window{Opens: w.Opens.UTC(), Closes: w.Closes.UTC()}
	if !w.valid() || !w.Closes.After(now) {
		return Window{}, ErrInvalidWindow
	}
	if sh.Site != site {
		return Window{}, ErrSiteMismatch
	}
	if sh.Cancelled {
		return Window{}, ErrShiftCancelled
	}
	if (kind == KindVET && w.Closes.After(sh.Start)) || (kind == KindVTO && w.Closes.After(sh.End)) {
		return Window{}, ErrWindowAfterShift
	}
	return w, nil
}

func checkShape(site shared.SiteCode, shift shared.ScheduledShiftId, path shared.QualificationName, kind Kind, heads int, reason Reason, now time.Time) error {
	if !site.Valid() {
		return shared.ErrInvalidSiteCode
	}
	if !shift.Valid() {
		return shared.ErrInvalidScheduledShiftId
	}
	if !path.Valid() {
		return shared.ErrInvalidQualificationName
	}
	if !kind.Valid() {
		return ErrInvalidKind
	}
	if !validReason(kind, reason) {
		return ErrInvalidReason
	}
	if heads < 1 || heads > MaxHeads {
		return ErrInvalidHeads
	}
	if now.IsZero() {
		return ErrInvalidInstant
	}
	return nil
}

func validReason(k Kind, r Reason) bool {
	_, err := ParseReason(k, string(r))
	return err == nil
}

// checkCap refuses a VET with no open gap, a VTO with no surplus and heads above either.
func checkCap(kind Kind, heads int, cov Coverage) error {
	capacity, none := cov.Gap(), ErrNoGap
	if kind == KindVTO {
		capacity, none = cov.Surplus(), ErrNoSurplus
	}
	if capacity < 1 {
		return none
	}
	if heads > capacity {
		return &HeadsAboveCapError{Heads: heads, Cap: capacity}
	}
	return nil
}

// Accept takes one head for the associate. An associate who already holds a head of the offer is a replay: nothing changes,
// nothing is raised and replayed is true, whatever the state of the offer is now. Otherwise the offer must be OPEN
// (a *TransitionError) and now inside the window (ErrOutsideWindow). The version moves once and FlexOfferAccepted is raised
// with the count; the last head moves it once more, to FILLED, and raises FlexOfferClosed with the reason FILLED.
func (o *Offer) Accept(who shared.AssociateId, now time.Time) (replayed bool, err error) {
	if now.IsZero() {
		return false, ErrInvalidInstant
	}
	if !who.Valid() {
		return false, shared.ErrInvalidAssociateId
	}
	if o.Has(who) {
		return true, nil
	}
	if o.state != StateOpen {
		return false, &TransitionError{State: o.state}
	}
	if !o.window.Contains(now) {
		return false, ErrOutsideWindow
	}
	at := o.touch(now)
	o.acceptances = append(o.acceptances, Acceptance{Associate: who, At: at})
	o.events = append(o.events, FlexOfferAccepted{o.header(at)})
	if len(o.acceptances) == o.heads {
		o.finish(StateFilled, CloseFilled, now)
	}
	return false, nil
}

// Withdraw closes an OPEN offer on a planner's decision: WITHDRAWN while the window is open and WINDOW_ENDED once it is over.
func (o *Offer) Withdraw(now time.Time) error {
	if now.IsZero() {
		return ErrInvalidInstant
	}
	if o.state != StateOpen {
		return &TransitionError{State: o.state}
	}
	reason := CloseWithdrawn
	if !now.Before(o.window.Closes) {
		reason = CloseWindowEnded
	}
	o.finish(StateClosed, reason, now)
	return nil
}

// ClosureReason says why an OPEN offer no longer stands, if it does not: the shift is cancelled, the gap a VET answered is
// closed or the surplus a VTO answered is gone, or the window is over, in that order. An offer that is not OPEN has none.
func (o *Offer) ClosureReason(cov Coverage, shiftCancelled bool, now time.Time) (CloseReason, bool) {
	if o.state != StateOpen {
		return "", false
	}
	if shiftCancelled {
		return CloseShiftCancelled, true
	}
	if o.kind == KindVET && cov.Gap() < 1 {
		return CloseGapClosed, true
	}
	if o.kind == KindVTO && cov.Surplus() < 1 {
		return CloseSurplusGone, true
	}
	if !now.Before(o.window.Closes) {
		return CloseWindowEnded, true
	}
	return "", false
}

// CloseIfStale closes the offer when ClosureReason finds it no longer stands, in the unit of work of the change that made it
// stale, and reports whether it did. An offer that stands is left as it is.
func (o *Offer) CloseIfStale(cov Coverage, shiftCancelled bool, now time.Time) (bool, error) {
	if now.IsZero() {
		return false, ErrInvalidInstant
	}
	reason, stale := o.ClosureReason(cov, shiftCancelled, now)
	if !stale {
		return false, nil
	}
	o.finish(StateClosed, reason, now)
	return true, nil
}

// bound is the instant the window of an offer may not pass on this shift: the start for a VET (extra time is taken before the
// shift starts) and the end for a VTO (time off can be taken until it ends).
func (o *Offer) bound(sh Shift) time.Time {
	if o.kind == KindVET {
		return sh.Start
	}
	return sh.End
}

// WithinShiftBound reports whether the instant is before the bound the offer is held to on the shift as it is now.
func (o *Offer) WithinShiftBound(sh Shift, at time.Time) bool { return at.Before(o.bound(sh)) }

// CloseIfOutsideShift closes an OPEN offer whose window ends after the bound of the shift as it is now (SHIFT_RESCHEDULED), in
// the unit of work of the reschedule that moved the shift, and reports whether it did. An offer that is not open, or whose window
// ends at or before the bound, is left as it is.
func (o *Offer) CloseIfOutsideShift(sh Shift, now time.Time) (bool, error) {
	if now.IsZero() {
		return false, ErrInvalidInstant
	}
	if o.state != StateOpen || !o.window.Closes.After(o.bound(sh)) {
		return false, nil
	}
	o.finish(StateClosed, CloseShiftRescheduled, now)
	return true, nil
}

// finish ends the offer: one transition, one event.
func (o *Offer) finish(to State, reason CloseReason, now time.Time) {
	at := o.touch(now)
	o.state, o.closeReason, o.closedAt = to, reason, at
	o.events = append(o.events, FlexOfferClosed{Header: o.header(at), Reason: reason})
}

// touch bumps the version and moves the update time; a now behind the last change (the clocks of two instances differ) is
// taken as that change, so the offer and its events never go back in time.
func (o *Offer) touch(now time.Time) time.Time {
	if now.Before(o.updatedAt) {
		now = o.updatedAt
	}
	o.updatedAt = now
	o.version = o.version.Next()
	return now
}

// PullEvents returns the events raised since the last call and forgets them.
func (o *Offer) PullEvents() []Event {
	events := o.events
	o.events = nil
	return events
}

// Has reports whether the associate holds a head of the offer.
func (o *Offer) Has(who shared.AssociateId) bool {
	for _, a := range o.acceptances {
		if a.Associate == who {
			return true
		}
	}
	return false
}

// Id returns the identity of the offer.
func (o *Offer) Id() Id { return o.id }

// Site returns the site of the offer.
func (o *Offer) Site() shared.SiteCode { return o.site }

// Shift returns the scheduled shift the offer is about.
func (o *Offer) Shift() shared.ScheduledShiftId { return o.shift }

// Path returns the process path the offer is about, the key the coverage uses.
func (o *Offer) Path() shared.QualificationName { return o.path }

// Kind returns VET or VTO.
func (o *Offer) Kind() Kind { return o.kind }

// HeadsOffered returns the heads the offer holds.
func (o *Offer) HeadsOffered() int { return o.heads }

// HeadsAccepted returns the heads taken so far.
func (o *Offer) HeadsAccepted() int { return len(o.acceptances) }

// Window returns the open window.
func (o *Offer) Window() Window { return o.window }

// Reason returns the reason code of the offer.
func (o *Offer) Reason() Reason { return o.reason }

// State returns the lifecycle state.
func (o *Offer) State() State { return o.state }

// CloseReason returns how the offer ended, the empty code while it is open.
func (o *Offer) CloseReason() CloseReason { return o.closeReason }

// Version returns the version of the offer.
func (o *Offer) Version() shared.Version { return o.version }

// OpenedAt returns the time the offer was opened.
func (o *Offer) OpenedAt() time.Time { return o.openedAt }

// ClosedAt returns the time the offer ended, the zero time while it is open.
func (o *Offer) ClosedAt() time.Time { return o.closedAt }

// UpdatedAt returns the time of the last transition.
func (o *Offer) UpdatedAt() time.Time { return o.updatedAt }

// Acceptances returns the heads taken, in the order they were taken.
func (o *Offer) Acceptances() []Acceptance { return append([]Acceptance(nil), o.acceptances...) }

// ExpiredAt reports whether the offer has run out of time at now: it is still OPEN (nothing closes an offer by the passing of
// time) and the closing instant, which the window excludes, has come. It is read from a clock when an offer is shown and is
// neither stored nor announced.
func (o *Offer) ExpiredAt(now time.Time) bool {
	return o.state == StateOpen && !now.Before(o.window.Closes)
}

// SummaryExpiredAt is ExpiredAt for the columns of a listing: the state and the closing instant.
func SummaryExpiredAt(s State, closes, now time.Time) bool {
	return s == StateOpen && !now.Before(closes)
}

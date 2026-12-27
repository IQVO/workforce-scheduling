package flex

import (
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// AcceptanceSnapshot is the persisted form of an Acceptance.
type AcceptanceSnapshot struct {
	AssociateId string
	At          time.Time
}

// Snapshot is the persisted form of an Offer. The instants are UTC; ClosedAt is the zero time while the offer is open and
// CloseReason is empty then.
type Snapshot struct {
	Id          string
	Site        string
	ShiftId     string
	Path        string
	Kind        string
	Heads       int
	Opens       time.Time
	Closes      time.Time
	Reason      string
	State       string
	CloseReason string
	Version     int64
	OpenedAt    time.Time
	ClosedAt    time.Time
	UpdatedAt   time.Time
	Acceptances []AcceptanceSnapshot
}

// Snapshot returns the persisted form of the offer. Pending events are not part of it.
func (o *Offer) Snapshot() Snapshot {
	acc := make([]AcceptanceSnapshot, 0, len(o.acceptances))
	for _, a := range o.acceptances {
		acc = append(acc, AcceptanceSnapshot{AssociateId: a.Associate.String(), At: a.At})
	}
	return Snapshot{
		Id: o.id.String(), Site: o.site.String(), ShiftId: o.shift.String(), Path: o.path.String(), Kind: string(o.kind), Heads: o.heads,
		Opens: o.window.Opens, Closes: o.window.Closes, Reason: string(o.reason), State: string(o.state), CloseReason: string(o.closeReason),
		Version: int64(o.version), OpenedAt: o.openedAt, ClosedAt: o.closedAt, UpdatedAt: o.updatedAt, Acceptances: acc,
	}
}

// Restore rebuilds an offer from its snapshot and re-checks every invariant, the combinations of state, close reason, stamps,
// acceptances and version among them. Any broken invariant is ErrInvalidSnapshot (wrapping the cause when there is one). The
// restored offer has no pending events.
func Restore(snap Snapshot) (*Offer, error) {
	o := &Offer{
		id: Id(snap.Id), site: shared.SiteCode(snap.Site), shift: shared.ScheduledShiftId(snap.ShiftId), path: shared.QualificationName(snap.Path),
		kind: Kind(snap.Kind), heads: snap.Heads, window: Window{Opens: snap.Opens.UTC(), Closes: snap.Closes.UTC()}, reason: Reason(snap.Reason),
		state: State(snap.State), closeReason: CloseReason(snap.CloseReason), version: shared.Version(snap.Version),
		openedAt: snap.OpenedAt, closedAt: snap.ClosedAt, updatedAt: snap.UpdatedAt,
	}
	for _, a := range snap.Acceptances {
		o.acceptances = append(o.acceptances, Acceptance{Associate: shared.AssociateId(a.AssociateId), At: a.At})
	}
	if !o.id.Valid() {
		return nil, snapshotError(ErrInvalidId)
	}
	if !o.site.Valid() {
		return nil, snapshotError(shared.ErrInvalidSiteCode)
	}
	if !o.shift.Valid() {
		return nil, snapshotError(shared.ErrInvalidScheduledShiftId)
	}
	if !o.path.Valid() {
		return nil, snapshotError(shared.ErrInvalidQualificationName)
	}
	if !o.kind.Valid() {
		return nil, snapshotError(ErrInvalidKind)
	}
	if !validReason(o.kind, o.reason) {
		return nil, snapshotError(ErrInvalidReason)
	}
	if o.heads < 1 || o.heads > MaxHeads {
		return nil, snapshotError(ErrInvalidHeads)
	}
	if !o.window.valid() {
		return nil, snapshotError(ErrInvalidWindow)
	}
	if !o.validLifecycle() {
		return nil, ErrInvalidSnapshot
	}
	return o, nil
}

// validLifecycle checks the state, the close reason, the stamps, the acceptances and the version against each other.
func (o *Offer) validLifecycle() bool {
	if !o.state.Valid() || o.openedAt.IsZero() || len(o.acceptances) > o.heads {
		return false
	}
	if !o.validEnd() || int64(o.version) != int64(1+len(o.acceptances)+o.endTransitions()) {
		return false
	}
	return o.stampsInOrder()
}

// validEnd checks what the state says of the close reason and the close stamp: an open offer has neither, a filled one is
// full and says FILLED, a closed one is not full and says a reason that fits its kind.
func (o *Offer) validEnd() bool {
	switch o.state {
	case StateOpen:
		return o.closeReason == "" && o.closedAt.IsZero() && len(o.acceptances) < o.heads
	case StateFilled:
		return o.closeReason == CloseFilled && !o.closedAt.IsZero() && len(o.acceptances) == o.heads && o.endFitsTheWindow()
	}
	return o.closeReason.validFor(o.kind) && !o.closedAt.IsZero() && len(o.acceptances) < o.heads && o.endFitsTheWindow()
}

// endFitsTheWindow checks the close reasons that say where the end is in the window: a fill and a withdrawal come before the
// closing instant (an acceptance and a withdrawal inside the window), the end of the window at or after it. The other reasons come
// when the change that causes them does, so the window says nothing of them.
func (o *Offer) endFitsTheWindow() bool {
	before := o.closedAt.Before(o.window.Closes)
	switch o.closeReason {
	case CloseFilled, CloseWithdrawn:
		return before
	case CloseWindowEnded:
		return !before
	}
	return true
}

func (o *Offer) endTransitions() int {
	if o.state == StateOpen {
		return 0
	}
	return 1
}

// stampsInOrder checks that every acceptance came after the one before it, by distinct associates, that the end came after
// them all and that the update time is the last stamp.
func (o *Offer) stampsInOrder() bool {
	last := o.openedAt
	seen := map[shared.AssociateId]bool{}
	for _, a := range o.acceptances {
		if !a.Associate.Valid() || seen[a.Associate] || a.At.Before(last) {
			return false
		}
		seen[a.Associate] = true
		last = a.At
	}
	if !o.closedAt.IsZero() {
		if o.closedAt.Before(last) {
			return false
		}
		last = o.closedAt
	}
	return o.updatedAt.Equal(last)
}

func snapshotError(cause error) error { return fmt.Errorf("%w: %w", ErrInvalidSnapshot, cause) }

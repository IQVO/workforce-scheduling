package timeoff

import (
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Snapshot is the persisted form of a Request. The instants are UTC; a stamp that does not apply is the zero time.
type Snapshot struct {
	Id          string
	Site        string
	AssociateId string
	WindowStart time.Time
	WindowEnd   time.Time
	Reason      string
	State       string
	Version     int64
	RequestedAt time.Time
	ApprovedAt  time.Time
	DeclinedAt  time.Time
	CancelledAt time.Time
	UpdatedAt   time.Time
}

// Snapshot returns the persisted form of the request. Pending events are not part of it.
func (r Request) Snapshot() Snapshot {
	return Snapshot{
		Id: r.id.String(), Site: r.site.String(), AssociateId: r.associate.String(), WindowStart: r.window.Start, WindowEnd: r.window.End,
		Reason: r.reason.String(), State: string(r.state), Version: int64(r.version), RequestedAt: r.requestedAt,
		ApprovedAt: r.approvedAt, DeclinedAt: r.declinedAt, CancelledAt: r.cancelledAt, UpdatedAt: r.updatedAt,
	}
}

// Restore rebuilds a request from its snapshot and re-checks every invariant, the combinations of state and stamps among
// them: only the stamps a state can have are set and the version is one plus the decisions taken. Any broken invariant is
// ErrInvalidSnapshot (wrapping the cause when there is one). The restored request has no pending events.
func Restore(snap Snapshot) (*Request, error) {
	r := &Request{
		id: Id(snap.Id), site: shared.SiteCode(snap.Site), associate: shared.AssociateId(snap.AssociateId),
		window: Window{Start: snap.WindowStart.UTC(), End: snap.WindowEnd.UTC()}, reason: Reason(snap.Reason), state: State(snap.State),
		version: shared.Version(snap.Version), requestedAt: snap.RequestedAt, approvedAt: snap.ApprovedAt,
		declinedAt: snap.DeclinedAt, cancelledAt: snap.CancelledAt, updatedAt: snap.UpdatedAt,
	}
	switch {
	case !r.id.Valid():
		return nil, snapshotError(ErrInvalidId)
	case !r.site.Valid():
		return nil, snapshotError(shared.ErrInvalidSiteCode)
	case !r.associate.Valid():
		return nil, snapshotError(shared.ErrInvalidAssociateId)
	case !r.window.valid():
		return nil, snapshotError(ErrInvalidWindow)
	case !r.reason.Valid():
		return nil, snapshotError(ErrInvalidReason)
	case !r.validLifecycle():
		return nil, ErrInvalidSnapshot
	}
	return r, nil
}

// stamp says whether a decision stamp is required, forbidden or free in a state.
type stamp uint8

const (
	never stamp = iota
	always
	maybe
)

// lifecycle is, for each state, what the approval, the decline and the cancellation stamps may be: an approved request
// has its approval and no other, a cancelled one has its cancellation and, if it was approved first, the approval.
var lifecycle = map[State][3]stamp{
	StateRequested: {never, never, never},
	StateApproved:  {always, never, never},
	StateDeclined:  {never, always, never},
	StateCancelled: {maybe, never, always},
}

func (s stamp) allows(set bool) bool { return s == maybe || (s == always) == set }

// validLifecycle checks the state, the stamps and the version against each other.
func (r *Request) validLifecycle() bool {
	want, ok := lifecycle[r.state]
	if !ok || r.requestedAt.IsZero() {
		return false
	}
	set := [3]bool{!r.approvedAt.IsZero(), !r.declinedAt.IsZero(), !r.cancelledAt.IsZero()}
	decisions := 0
	for i, w := range want {
		if !w.allows(set[i]) {
			return false
		}
		if set[i] {
			decisions++
		}
	}
	return int64(r.version) == int64(1+decisions) && r.stampsInOrder()
}

// stampsInOrder checks that every decision came after the one before it and that the update time is the last stamp.
func (r *Request) stampsInOrder() bool {
	last := r.requestedAt
	for _, at := range []time.Time{r.approvedAt, r.declinedAt, r.cancelledAt} {
		if at.IsZero() {
			continue
		}
		if at.Before(last) {
			return false
		}
		last = at
	}
	return r.updatedAt.Equal(last)
}

func snapshotError(cause error) error { return fmt.Errorf("%w: %w", ErrInvalidSnapshot, cause) }

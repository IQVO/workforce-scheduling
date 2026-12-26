package timeoff

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Event is a domain event raised by a Request.
type Event interface {
	// EventName returns the past-tense name of the event.
	EventName() string
}

// TimeOffApproved is raised when a request is approved: the associate is away from From to To (UTC, To excluded). It is the
// only event of the aggregate. A request, a decline and a cancellation are internal, and so is the cancellation of an
// approved request, because no consumer of this event exists yet (ADR 0018). A consumer keeps the highest version per
// time off id.
type TimeOffApproved struct {
	Site        shared.SiteCode
	TimeOffId   Id
	AssociateId shared.AssociateId
	From        time.Time
	To          time.Time
	Reason      Reason
	Version     shared.Version
	OccurredAt  time.Time
}

// EventName returns "TimeOffApproved".
func (TimeOffApproved) EventName() string { return "TimeOffApproved" }

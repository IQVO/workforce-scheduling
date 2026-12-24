// Package availability is the outbound adapter of the seam of time off: the windows in which an associate cannot
// be scheduled. Time off is not a concept of this service yet, so the adapter that ships blocks nothing; a later
// one that reads approved time off replaces it behind the same port and no rule of the roster changes.
package availability

import (
	"context"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// NoTimeOff is the ports.AvailabilityPort of a service that knows no time off: nobody is ever blocked.
type NoTimeOff struct{}

var _ ports.AvailabilityPort = NoTimeOff{}

// Blocked returns no window, whoever the associate is and whatever the span.
func (NoTimeOff) Blocked(context.Context, shared.AssociateId, time.Time, time.Time) ([]schedule.Window, error) {
	return nil, nil
}

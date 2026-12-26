package repository

import (
	"errors"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// ErrInvalidTimeOffFilter is returned by a time off repository for a filter it cannot serve: a non-positive limit, a state
// that is not one or a span that ends when it starts or before.
var ErrInvalidTimeOffFilter = errors.New("repository: invalid time off filter")

// TimeOffCursor is the key a listing of time off requests is ordered by: the site, the associate and the id, each in byte
// order.
type TimeOffCursor struct {
	Site      shared.SiteCode
	Associate shared.AssociateId
	Id        timeoff.Id
}

// TimeOffFilter narrows a listing of time off requests. A zero field narrows nothing, except Limit, which must be positive.
// From and To, when both are set, keep the requests whose window overlaps the span From..To (an end that touches the start
// of the other does not overlap). The listing is ordered by (site, associate, id) in byte order and starts strictly after
// After.
type TimeOffFilter struct {
	Site      shared.SiteCode
	Associate shared.AssociateId
	State     timeoff.State
	From      time.Time
	To        time.Time
	After     *TimeOffCursor
	Limit     int
}

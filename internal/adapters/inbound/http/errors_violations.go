package http

import (
	"errors"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// violationBody is one rule one assignment of a refused publication breaks: the problem slug of the rule, the
// assignment and the numbers of the breach (never a name or free text).
type violationBody struct {
	Code             string `json:"code"`
	AssociateID      string `json:"associate_id"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
	Detail           string `json:"detail,omitempty"`
}

// violationsOf lists the violations of a refused publication and how many there are in all; nil and 0 for any
// other error.
func violationsOf(err error) ([]violationBody, int) {
	np, ok := schedule.AsNotPublishable(err)
	if !ok {
		return nil, 0
	}
	out := make([]violationBody, 0, len(np.Violations))
	for _, v := range np.Violations {
		code := internalProblem.slug
		if e, ok := entryFor(v.Err); ok && !errors.Is(v.Err, schedule.ErrNotPublishable) {
			code = e.p.slug
		}
		out = append(out, violationBody{Code: code, AssociateID: v.Associate.String(), ScheduledShiftID: v.Shift.String(), Detail: v.Detail})
	}
	return out, np.Total
}

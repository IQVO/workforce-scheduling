package usecases

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

func toTimeOffView(r *timeoff.Request) views.TimeOffView {
	w := r.Window()
	return views.TimeOffView{
		Id: r.Id().String(), Site: r.Site().String(), AssociateId: r.Associate().String(),
		From: instant(w.Start), To: instant(w.End), ReasonCode: r.Reason().String(), State: string(r.State()), Version: int64(r.Version()),
		RequestedAt: instant(r.RequestedAt()), ApprovedAt: stampInstant(r.ApprovedAt()), DeclinedAt: stampInstant(r.DeclinedAt()),
		CancelledAt: stampInstant(r.CancelledAt()), UpdatedAt: instant(r.UpdatedAt()),
	}
}

// stampInstant is the instant, or the empty text for the zero time of a stamp that does not apply.
func stampInstant(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return instant(t)
}

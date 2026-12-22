package usecases

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func toProfileView(p *profile.WorkProfile) views.WorkProfileView {
	quals := p.Qualifications()
	out := make([]views.QualificationView, 0, len(quals))
	for _, q := range quals {
		out = append(out, views.QualificationView{Name: q.Name.String(), ValidFrom: q.ValidFrom.String(), ValidUntil: dayText(q.ValidUntil)})
	}
	return views.WorkProfileView{
		AssociateId: p.AssociateId().String(), HomeSite: p.HomeSite().String(), Employment: string(p.Employment()),
		ContractedWeeklyMinutes: p.ContractedWeeklyMinutes(), EngagementEndsOn: dayText(p.EngagementEndsOn()),
		Qualifications: out, Version: int64(p.Version()),
		RegisteredAt: p.RegisteredAt().UTC().Format(time.RFC3339), UpdatedAt: p.UpdatedAt().UTC().Format(time.RFC3339),
	}
}

// dayText is the YYYY-MM-DD text of a day, empty for the zero date.
func dayText(d shared.LocalDate) string {
	if d.IsZero() {
		return ""
	}
	return d.String()
}

// sinkEvents hands the events of a profile to the event sink, whose element type is the one-method
// interface every domain event satisfies.
func sinkEvents(evs []profile.Event) []calendar.Event {
	out := make([]calendar.Event, 0, len(evs))
	for _, ev := range evs {
		out = append(out, ev)
	}
	return out
}

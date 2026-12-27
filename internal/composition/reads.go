package composition

import (
	"context"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

// Reads is the read-only seam of the A2A agent (docs/adr/0022): the seven gets and lists of the use cases behind the REST reads
// and nothing else. cmd/a2a hands it to the agent in place of UseCases, so no publication, assignment, decision or offer change
// is reachable from the agent: its adapter names no write use case, and the value it holds has no method that is one. It
// satisfies the adapter's Reads interface without importing it (nothing but cmd imports the adapter).
type Reads struct {
	schedules *usecases.ScheduleService
	coverage  *usecases.CoverageService
	adherence *usecases.AdherenceService
	timeOff   *usecases.TimeOffService
	flex      *usecases.FlexService
}

// NewReads takes the read services of uc and keeps nothing else of it.
func NewReads(uc UseCases) Reads {
	return Reads{schedules: uc.Schedules, coverage: uc.Coverage, adherence: uc.Adherence, timeOff: uc.TimeOff, flex: uc.Flex}
}

// GetSchedule returns one work schedule with its assignments.
func (r Reads) GetSchedule(ctx context.Context, ref usecases.ScheduleRef) (views.ScheduleDetailView, error) {
	return r.schedules.GetSchedule(ctx, ref)
}

// ListCoverage lists the coverage rows of a filter.
func (r Reads) ListCoverage(ctx context.Context, q usecases.CoverageQuery) (views.CoveragePage, error) {
	return r.coverage.ListCoverage(ctx, q)
}

// ListAdherence lists the adherence rows of a filter.
func (r Reads) ListAdherence(ctx context.Context, q usecases.AdherenceQuery) (views.AdherencePage, error) {
	return r.adherence.ListAdherence(ctx, q)
}

// GetTimeOff returns one time off request.
func (r Reads) GetTimeOff(ctx context.Context, id string) (views.TimeOffView, error) {
	return r.timeOff.GetTimeOff(ctx, id)
}

// ListTimeOff lists the time off requests of a filter.
func (r Reads) ListTimeOff(ctx context.Context, q usecases.TimeOffQuery) (views.TimeOffPage, error) {
	return r.timeOff.ListTimeOff(ctx, q)
}

// GetFlexOffer returns one flex offer with its acceptances.
func (r Reads) GetFlexOffer(ctx context.Context, id string) (views.FlexOfferDetailView, error) {
	return r.flex.GetFlexOffer(ctx, id)
}

// ListFlexOffers lists the flex offers of a filter.
func (r Reads) ListFlexOffers(ctx context.Context, q usecases.FlexQuery) (views.FlexOfferPage, error) {
	return r.flex.ListFlexOffers(ctx, q)
}

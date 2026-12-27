package usecases

import (
	"context"
	"errors"
	"fmt"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

// ProjectKPI applies one fact of this context's own events to the KPI projection (ADR 0021): the claim on the CloudEvents id
// and the version-guarded write of the fact happen in the store's one unit of work, so a redelivery is a no-op, an older
// event that arrives late changes nothing and a failure leaves nothing behind.
type ProjectKPI struct {
	Store ports.KPIProjection
}

// Execute validates the fact and applies it. A fact that breaks its event's contract returns an error wrapping
// kpi.ErrInvalidFact before anything is claimed. The outcome is OutcomeDuplicate for an id already applied and
// OutcomeApplied otherwise (an applied event may still change no row: a lower version is not news to the projection).
func (uc *ProjectKPI) Execute(ctx context.Context, ev repository.KPIEvent, fact kpi.Fact) (string, error) {
	if ev.ID == "" || ev.Time.IsZero() {
		return "", fmt.Errorf("%w: the event has no id or no time", kpi.ErrInvalidFact)
	}
	if err := fact.Validate(); err != nil {
		return "", err
	}
	applied, err := uc.Store.Apply(ctx, ev, fact)
	if err != nil {
		return "", err
	}
	if !applied {
		return OutcomeDuplicate, nil
	}
	return OutcomeApplied, nil
}

// IsPermanentKPI tells a failure no retry can fix (the fact breaks the contract, or the store refused the data itself) from
// one that is the environment's.
func IsPermanentKPI(err error) bool {
	return errors.Is(err, kpi.ErrInvalidFact) || errors.Is(err, ports.ErrStoreRejected)
}

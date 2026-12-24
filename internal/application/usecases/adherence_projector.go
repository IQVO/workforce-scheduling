package usecases

import (
	"context"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// AdherenceProjector recomputes the adherence rows a cause made stale, inside the unit of work of that cause: a
// roster that published or was amended (ForSchedule), an attendance fact that arrived (ForAssociate). The rows are
// never patched: each time they are judged again from the assignments and the facts the store holds, so a replay or
// an out-of-order delivery converges. The events of the rows that just entered late or no_show go to the outbox in
// the same unit.
type AdherenceProjector struct {
	store  ports.AdherenceStore
	events ports.EventSink
	cfg    adherence.Config
}

// NewAdherenceProjector returns a projector; it panics on a configuration that breaks its limits, which boot has
// refused before (adherence.Config.Validate).
func NewAdherenceProjector(store ports.AdherenceStore, events ports.EventSink, cfg adherence.Config) *AdherenceProjector {
	if store == nil || events == nil {
		panic("usecases: the adherence projector needs the store and the event sink")
	}
	if err := cfg.Validate(); err != nil {
		panic(err)
	}
	return &AdherenceProjector{store: store, events: events, cfg: cfg}
}

// ForSchedule recomputes every row of the schedule. A draft schedule has none.
func (p *AdherenceProjector) ForSchedule(ctx context.Context, key schedule.ScheduleKey, now time.Time) error {
	sc, err := p.store.LoadSchedule(ctx, key)
	if err != nil || len(sc.Assignments)+len(sc.Stored) == 0 {
		return err
	}
	return p.commit(ctx, adherence.Recompute(sc, now, p.cfg))
}

// ForAssociate recomputes the rows an attendance fact of the associate at the instant at can move: the ones whose
// window it influences. The rest of what the store loaded only decides who owns which fact.
func (p *AdherenceProjector) ForAssociate(ctx context.Context, site shared.SiteCode, who shared.AssociateId, at, now time.Time) error {
	sc, err := p.store.LoadAssociate(ctx, site, who, at)
	if err != nil || len(sc.Assignments)+len(sc.Stored) == 0 {
		return err
	}
	var affected []adherence.Outcome
	for _, o := range adherence.Recompute(sc, now, p.cfg) {
		if adherence.Influences(o.Row.Start, o.Row.End, at) {
			affected = append(affected, o)
		}
	}
	return p.commit(ctx, affected)
}

// commit writes the rows that changed and appends the events, in the byte order of the keys.
func (p *AdherenceProjector) commit(ctx context.Context, outs []adherence.Outcome) error {
	return commitOutcomes(ctx, p.store, p.events, outs)
}

// commitOutcomes saves the rows of the outcomes that changed and puts the events of the ones that entered late or no
// show on the outbox, both in the unit of work of ctx.
func commitOutcomes(ctx context.Context, store ports.AdherenceStore, sink ports.EventSink, outs []adherence.Outcome) error {
	var rows []adherence.Row
	var evs []calendar.Event
	for _, o := range outs {
		if o.Changed {
			rows = append(rows, o.Row)
		}
		if o.Missed != nil {
			evs = append(evs, *o.Missed)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	if err := store.Save(ctx, rows); err != nil {
		return err
	}
	if len(evs) == 0 {
		return nil
	}
	return sink.Append(ctx, evs...)
}

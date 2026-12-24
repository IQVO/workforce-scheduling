package usecases

import (
	"context"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// MaxSweepPerPass is the most rows one batch of the sweeper judges: a pass drains batch after batch while it has time
// (SweepAdherence.Budget) and rows.
const MaxSweepPerPass = 500

// SweepAdherence judges the rows nothing ever arrived for: an assignment whose window started at least NoShowAfter ago
// and that still has no start is a no show, and that is a fact only time produces. Each row is claimed, judged, saved
// and its event put on the outbox in ONE unit of work, so a replica that finds the row locked skips it and two
// replicas never announce one row twice; a row is edge-triggered by the same rule as every other recompute.
//
// The sweeper judges nothing unless the facts of the floor are collected (Config.FactsCollected): with no consumer an
// absence proves nothing, and a pass takes no row.
type SweepAdherence struct {
	Store  ports.AdherenceStore
	Events ports.EventSink
	UoW    ports.UnitOfWork
	Clock  ports.Clock
	Config adherence.Config
	// Budget is how long a pass may keep draining after its first batch: a pass takes batches of MaxSweepPerPass rows
	// until none is due or the clock says Budget has gone by (the composition root gives half the interval). Zero is
	// one batch.
	Budget time.Duration
}

// Pass judges the due rows in batches of at most MaxSweepPerPass and returns how many rows it took. It reads the clock
// once to start, once per batch to judge at and once per batch to see whether the budget is spent.
func (s *SweepAdherence) Pass(ctx context.Context) (int, error) {
	if !s.Config.FactsCollected {
		return 0, nil
	}
	deadline := s.Clock.Now().Add(s.Budget)
	total := 0
	for {
		n, err := s.batch(ctx, s.Clock.Now())
		total += n
		if err != nil || n < MaxSweepPerPass || s.Budget <= 0 || !s.Clock.Now().Before(deadline) {
			return total, err
		}
	}
}

// batch judges up to MaxSweepPerPass due rows at now, each in a unit of work of its own.
func (s *SweepAdherence) batch(ctx context.Context, now time.Time) (int, error) {
	for n := 0; n < MaxSweepPerPass; n++ {
		more := false
		err := s.UoW.Do(ctx, func(ctx context.Context) error {
			entry, found, err := s.Store.ClaimDue(ctx, now, s.Config.NoShowAfter)
			if err != nil || !found {
				return err
			}
			more = true
			// The claimed row is pending: no start was ever matched to its window. It is judged against its own
			// window and no facts; the verdict is the one every recompute would give, and a shift the calendar
			// cancelled is cancelled, not a no show.
			row := entry.Row
			a := adherence.Assignment{Key: row.Key, Site: row.Site, From: row.From, To: row.To, Day: row.Day, Start: row.Start, End: row.End, ShiftCancel: entry.ShiftCancelled}
			outs := adherence.Recompute(adherence.Scope{Assignments: []adherence.Assignment{a}, Stored: []adherence.Row{row}}, now, s.Config)
			return commitOutcomes(ctx, s.Store, s.Events, outs)
		})
		if err != nil {
			return n, err
		}
		if !more {
			return n, nil
		}
	}
	return MaxSweepPerPass, nil
}

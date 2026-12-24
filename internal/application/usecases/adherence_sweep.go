package usecases

import (
	"context"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// MaxSweepPerPass is the most rows one pass of the sweeper judges: a backlog of any size drains over several passes,
// and a pass is never longer than the interval can carry.
const MaxSweepPerPass = 500

// SweepAdherence judges the rows nothing ever arrived for: an assignment whose window started at least NoShowAfter ago
// and that still has no start is a no show, and that is a fact only time produces. Each row is claimed, judged, saved
// and its event put on the outbox in ONE unit of work, so a replica that finds the row locked skips it and two
// replicas never announce one row twice; a row is edge-triggered by the same rule as every other recompute.
type SweepAdherence struct {
	Store  ports.AdherenceStore
	Events ports.EventSink
	UoW    ports.UnitOfWork
	Clock  ports.Clock
	Config adherence.Config
}

// Pass judges every due row, up to MaxSweepPerPass, and returns how many rows it took. It reads the clock once.
func (s *SweepAdherence) Pass(ctx context.Context) (int, error) {
	now := s.Clock.Now()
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

package housekeeping

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

// Passer is one pass of a sweep over the rows nothing arrived for; *usecases.SweepAdherence is the one that ships. A pass
// reads the clock of the use case it belongs to, so a test that wants a day to go by hands it a clock it moves.
type Passer interface {
	Pass(ctx context.Context) (int, error)
}

// SweepObserver is told when a pass of the loop finished and how many rows it judged.
type SweepObserver interface {
	SweepPass(rows int)
}

// AdherenceSweeper runs a pass at once and then every interval, until its context ends. A failed pass is logged and the
// loop goes on; it returns only after the pass in flight finished, so the caller can close the pool right after it.
type AdherenceSweeper struct {
	Sweep    Passer
	Observer SweepObserver // nil observes nothing
	Logger   *slog.Logger  // nil logs through slog's default
}

// Run runs the loop. The interval must be above zero: the composition root starts no loop for the interval 0.
func (s *AdherenceSweeper) Run(ctx context.Context, interval time.Duration) {
	runEvery(ctx, interval, s.pass)
}

func (s *AdherenceSweeper) pass(ctx context.Context) {
	logger := s.Logger
	if logger == nil {
		logger = slog.Default()
	}
	n, err := s.Sweep.Pass(ctx)
	if s.Observer != nil {
		s.Observer.SweepPass(n)
	}
	switch {
	case err != nil && ctx.Err() == nil:
		// a store error may quote a value of a row: no line break of it reaches the log
		logger.WarnContext(ctx, "adherence sweep failed", "judged", n, "error", strings.ReplaceAll(strings.ReplaceAll(err.Error(), "\r", ""), "\n", ""))
	case n > 0:
		logger.InfoContext(ctx, "adherence sweep", "judged", n)
	}
}

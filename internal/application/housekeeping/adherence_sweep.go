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

// SweepObserver is told when a pass of the loop finished and how many rows it judged; it is not told of a pass the context
// ended before it judged a row.
type SweepObserver interface {
	SweepPass(rows int)
}

// AdherenceSweeper runs a pass at once and then every interval, until its context ends. A failed pass is logged and the
// loop goes on; it returns only after the pass in flight finished, so the caller can close the pool right after it.
type AdherenceSweeper struct {
	Sweep    Passer
	Observer SweepObserver // nil observes nothing
	Logger   *slog.Logger  // nil logs through slog's default
	// Bound turns the error of a failed pass into the text that may be logged: bounded, valid UTF-8 (the composition root
	// gives the one the consumers use). Nil logs no text of the error: a store error may quote a value of a row.
	Bound func(error) string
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
	if s.Observer != nil && !abandoned(ctx, n, err) {
		s.Observer.SweepPass(n)
	}
	switch {
	case err != nil && ctx.Err() == nil:
		reason := "the text of the error is not logged"
		if s.Bound != nil {
			reason = strings.ReplaceAll(strings.ReplaceAll(s.Bound(err), "\r", ""), "\n", "") // a store error may quote a value of a row
		}
		logger.WarnContext(ctx, "adherence sweep failed", "judged", n, "error", reason)
	case n > 0:
		logger.InfoContext(ctx, "adherence sweep", "judged", n)
	}
}

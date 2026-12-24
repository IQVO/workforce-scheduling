package adherence

import (
	"time"
)

// Verdict is the judgement on one assignment at one instant.
type Verdict struct {
	Status       Status
	StartedAt    *time.Time
	EndedAt      *time.Time
	MinutesLate  int
	MinutesEarly int
}

// Judge decides the verdict on the window start..end from its facts, at the instant now. The facts are kept as the
// start side and the end side and one status is derived by one precedence: no_show over late over early_leave over
// on_time over pending.
//
//   - no_show: no start, facts are collected (Config.FactsCollected), and now is at or after start + NoShowAfter.
//   - late: the first start is after start + LateGrace (exactly the grace is still on time).
//   - early_leave: the last end is before end - EarlyLeaveTolerance (exactly the tolerance is still a full shift).
//   - on_time: a start, none of the above.
//   - pending: no start yet and no verdict due.
//
// Minutes are whole minutes, cut down. MinutesLate is the distance of the first start from the scheduled start
// (0 when it was not after it); MinutesEarly is how much earlier than the scheduled end the last end came (0 when
// it was not before it). Both are kept whatever the status, so a late associate who also left early shows both.
func Judge(start, end time.Time, f Facts, now time.Time, cfg Config) Verdict {
	v := Verdict{}
	if len(f.Starts) == 0 {
		v.Status = Pending
		if cfg.FactsCollected && !now.Before(start.Add(cfg.NoShowAfter)) {
			v.Status = NoShow
		}
		return v
	}
	first := earliest(f.Starts)
	v.StartedAt = &first
	if first.After(start) {
		v.MinutesLate = int(first.Sub(start) / time.Minute)
	}
	if len(f.Ends) > 0 {
		last := latest(f.Ends)
		v.EndedAt = &last
		if last.Before(end) {
			v.MinutesEarly = int(end.Sub(last) / time.Minute)
		}
	}
	if first.Sub(start) > cfg.LateGrace {
		v.Status = Late
		return v
	}
	if v.EndedAt != nil && end.Sub(*v.EndedAt) > cfg.EarlyLeaveTolerance {
		v.Status = EarlyLeave
		return v
	}
	v.Status = OnTime
	return v
}

func earliest(ts []time.Time) time.Time {
	m := ts[0]
	for _, t := range ts[1:] {
		if t.Before(m) {
			m = t
		}
	}
	return m
}

func latest(ts []time.Time) time.Time {
	m := ts[0]
	for _, t := range ts[1:] {
		if t.After(m) {
			m = t
		}
	}
	return m
}

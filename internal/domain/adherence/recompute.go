package adherence

import (
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Scope is what one recompute reads: the live assignments of published schedules, the rows stored for them and for
// assignments that are gone, and the attendance facts of the associates concerned. All of one site.
type Scope struct {
	Assignments []Assignment
	Stored      []Row
	Events      []Attendance
}

// Outcome is the result of a recompute for one row: the row as it must be stored, whether the store must write it,
// and the event to raise, when the row just entered late or no_show.
type Outcome struct {
	Row     Row
	Changed bool
	Missed  *ScheduleAdherenceMissed
}

// ScheduleAdherenceMissed is raised when an assignment enters late or no_show: never twice for one status of one
// row. A no_show that a late start turns into late raises again, at a higher version. Version is the version of the
// row; a consumer keeps the highest per key.
type ScheduleAdherenceMissed struct {
	Site             shared.SiteCode
	ScheduledShiftId shared.ScheduledShiftId
	Associate        shared.AssociateId
	Outcome          Status
	ScheduledStart   time.Time
	MinutesLate      int
	Version          shared.Version
	OccurredAt       time.Time
}

// EventName returns "ScheduleAdherenceMissed".
func (ScheduleAdherenceMissed) EventName() string { return "ScheduleAdherenceMissed" }

// ShouldRaise decides whether a status is news: only late and no_show are, and only when it is not the status the
// row announced last (or had marked as announced because it was too old to announce: MaxAnnounceAge).
func ShouldRaise(status, lastMissed Status) bool { return status.Missed() && status != lastMissed }

// Recompute judges every assignment in the scope at now and returns, in the byte order of the keys, one outcome
// per row that exists (an assignment, or a stored row whose assignment is gone). It is a pure function of the
// scope, the instant and the configuration: the arrival order of the attendance facts never changes it. A row
// whose assignment is gone, or whose shift the calendar cancelled, is cancelled. A new row starts at version 1;
// a row whose facts moved goes one version up; the announcement is not a fact. An assignment whose window has started
// and that has no stored row gets none: a row is only ever created while its window is ahead of the instant.
func Recompute(sc Scope, now time.Time, cfg Config) []Outcome {
	stored := map[Key]Row{}
	for _, r := range sc.Stored {
		stored[r.Key] = r
	}
	byAssociate := map[shared.AssociateId][]Assignment{}
	live := map[Key]Assignment{}
	for _, a := range sc.Assignments {
		live[a.Key] = a
		if !a.ShiftCancel {
			byAssociate[a.Associate] = append(byAssociate[a.Associate], a)
		}
	}
	evs := map[shared.AssociateId][]Attendance{}
	for _, e := range sc.Events {
		evs[e.Associate] = append(evs[e.Associate], e)
	}
	facts := map[Key]Facts{}
	for who, ws := range byAssociate {
		for i, f := range Match(ws, evs[who]) {
			facts[ws[i].Key] = f
		}
	}
	keys := map[Key]bool{}
	for k := range live {
		keys[k] = true
	}
	for k := range stored {
		keys[k] = true
	}
	sorted := make([]Key, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	slices.SortFunc(sorted, Key.Compare)
	out := make([]Outcome, 0, len(sorted))
	for _, k := range sorted {
		prev, had := stored[k]
		a, isLive := live[k]
		if !had && !now.Before(a.Start) {
			continue // a window that has started is never given a row after the fact (ADR 0016)
		}
		out = append(out, next(prev, had, a, isLive, facts[k], now, cfg))
	}
	return out
}

// next computes one row. A live assignment is judged; anything else is cancelled and keeps the window it had.
func next(prev Row, had bool, a Assignment, isLive bool, f Facts, now time.Time, cfg Config) Outcome {
	r := prev
	if isLive {
		r.Key, r.Site, r.From, r.To, r.Day, r.Start, r.End = a.Key, a.Site, a.From, a.To, a.Day, a.Start, a.End
		if a.ShiftCancel {
			r.Status, r.StartedAt, r.EndedAt, r.MinutesLate, r.MinutesEarly = Cancelled, nil, nil, 0, 0
		} else {
			v := Judge(a.Start, a.End, f, now, cfg)
			r.Status, r.StartedAt, r.EndedAt, r.MinutesLate, r.MinutesEarly = v.Status, v.StartedAt, v.EndedAt, v.MinutesLate, v.MinutesEarly
		}
	} else {
		r.Status, r.StartedAt, r.EndedAt, r.MinutesLate, r.MinutesEarly = Cancelled, nil, nil, 0, 0
	}
	changed := !had || differs(prev, r)
	raise := ShouldRaise(r.Status, r.LastMissed)
	if changed || raise {
		r.Version, r.EvaluatedAt = prev.Version+1, now
	}
	var ev *ScheduleAdherenceMissed
	if raise {
		r.LastMissed, changed = r.Status, true
		if now.Sub(r.Start) <= MaxAnnounceAge() { // later than that the row is marked as announced and nothing is raised
			ev = &ScheduleAdherenceMissed{
				Site: r.Site, ScheduledShiftId: r.Shift, Associate: r.Associate, Outcome: r.Status, ScheduledStart: r.Start,
				MinutesLate: r.MinutesLate, Version: shared.Version(r.Version), OccurredAt: now,
			}
		}
	}
	return Outcome{Row: r, Changed: changed, Missed: ev}
}

// differs reports whether the facts of two rows differ; the announcement, the version and the instant are not facts.
func differs(a, b Row) bool {
	return a.Site != b.Site || a.From != b.From || a.To != b.To || a.Day != b.Day || !a.Start.Equal(b.Start) || !a.End.Equal(b.End) ||
		a.Status != b.Status || !sameInstant(a.StartedAt, b.StartedAt) || !sameInstant(a.EndedAt, b.EndedAt) ||
		a.MinutesLate != b.MinutesLate || a.MinutesEarly != b.MinutesEarly
}

func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

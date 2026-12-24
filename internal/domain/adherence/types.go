package adherence

import (
	"bytes"
	"cmp"
	"errors"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrInvalidConfig is returned for grace values that break their limits.
var ErrInvalidConfig = errors.New("invalid adherence configuration")

// ErrInvalidAttendance is returned for an attendance fact that breaks the published contract of the producer. No
// retry can fix it: a consumer sends the message to its dead-letter topic.
var ErrInvalidAttendance = errors.New("invalid attendance fact")

// The fixed limits of the matching rule (ADR 0016), in minutes: constants of plain integers, turned into durations by
// the functions below.
const (
	maxGraceMinutes       = 480
	startLeadMinutes      = 120
	maxPairSpanMinutes    = 1440
	maxFutureSkewMinutes  = 60
	maxAnnounceAgeMinutes = 1440
	horizonMinutes        = 4320
)

// Horizon is how far either way from an instant a recompute reads the windows and the facts of an associate: 72 hours.
// A shift is at most 16 hours long, so everything that can move the verdict on an assignment the instant touches
// (the facts from StartLead before its start to MaxPairSpan after its end, and the windows that could own them) lies
// inside it.
func Horizon() time.Duration { return minutes(horizonMinutes) }

func minutes(n int) time.Duration { return time.Duration(n) * time.Minute }

// MaxGrace is the longest any of the three configured values may be: 8 hours.
func MaxGrace() time.Duration { return minutes(maxGraceMinutes) }

// StartLead is how long before the window start an associate may start and still be matched to that window: 2 hours.
func StartLead() time.Duration { return minutes(startLeadMinutes) }

// MaxPairSpan is the longest an end may come after its start to be paired with it: 24 hours.
func MaxPairSpan() time.Duration { return minutes(maxPairSpanMinutes) }

// MaxFutureSkew is how far ahead of the clock of this service an attendance fact may be stamped and still be applied:
// 1 hour. A fact up to that far ahead is applied with its instant clamped to the clock (Record.Clamped); a fact further
// ahead is malformed.
func MaxFutureSkew() time.Duration { return minutes(maxFutureSkewMinutes) }

// MaxAnnounceAge is how long after the scheduled start a miss may still be announced: 24 hours. A row that enters late
// or no_show later than that is judged all the same and marked as announced, but no event is raised: a backlog left by
// an outage or a first enable must not burst into the planners' alerts.
func MaxAnnounceAge() time.Duration { return minutes(maxAnnounceAgeMinutes) }

// Status is the verdict on one assignment.
type Status string

// The statuses of a row.
const (
	Pending    Status = "pending"
	OnTime     Status = "on_time"
	Late       Status = "late"
	NoShow     Status = "no_show"
	EarlyLeave Status = "early_leave"
	Cancelled  Status = "cancelled"
)

// Valid reports whether s is one of the six statuses.
func (s Status) Valid() bool {
	switch s {
	case Pending, OnTime, Late, NoShow, EarlyLeave, Cancelled:
		return true
	}
	return false
}

// Missed reports whether the status is one the planner is alerted to.
func (s Status) Missed() bool { return s == Late || s == NoShow }

// Config holds the three tolerances. They are environment values for now and move into the WorkRulePolicy of the
// site later (ADR 0016).
type Config struct {
	// LateGrace is how long after the scheduled start a start still counts as on time.
	LateGrace time.Duration
	// NoShowAfter is how long after the scheduled start, with no start seen, the associate is a no show.
	NoShowAfter time.Duration
	// EarlyLeaveTolerance is how much earlier than the scheduled end an end may come and still count as a full shift.
	EarlyLeaveTolerance time.Duration
	// FactsCollected says that this deployment collects the attendance facts (the consumer group is set). Only then is
	// the absence of a start a no show: without it the floor is silent and an absence proves nothing, so a row with
	// no start stays pending whatever the clock says.
	FactsCollected bool
}

// DefaultConfig is what the environment variables default to: the group is unset, so no facts are collected.
func DefaultConfig() Config {
	return Config{LateGrace: minutes(10), NoShowAfter: minutes(60), EarlyLeaveTolerance: minutes(10)}
}

// Validate checks every value is within 0..MaxGrace, NoShowAfter is above zero and not below LateGrace.
func (c Config) Validate() error {
	if c.LateGrace < 0 || c.LateGrace > MaxGrace() || c.EarlyLeaveTolerance < 0 || c.EarlyLeaveTolerance > MaxGrace() ||
		c.NoShowAfter <= 0 || c.NoShowAfter > MaxGrace() {
		return ErrInvalidConfig
	}
	if c.NoShowAfter < c.LateGrace {
		return ErrInvalidConfig
	}
	return nil
}

// Kind is the kind of an attendance fact.
type Kind string

// The kinds of attendance fact.
const (
	Started Kind = "started"
	Ended   Kind = "ended"
)

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool { return k == Started || k == Ended }

// Attendance is one fact of the floor as the producer stamped it: the associate's shift started or ended, at an
// instant. ID is the CloudEvents id, used only to order two facts of one instant.
type Attendance struct {
	ID        string
	Associate shared.AssociateId
	Kind      Kind
	At        time.Time
}

// Key names one row: the assignment of an associate to a scheduled shift.
type Key struct {
	Shift     shared.ScheduledShiftId
	Associate shared.AssociateId
}

// Compare orders keys by the bytes of the shift id and then of the associate: the order of every lock and listing.
func (k Key) Compare(o Key) int {
	return cmp.Or(cmp.Compare(k.Shift.String(), o.Shift.String()), bytes.Compare([]byte(k.Associate), []byte(o.Associate)))
}

// Valid reports whether both parts are well formed.
func (k Key) Valid() bool { return k.Shift.Valid() && k.Associate.Valid() }

// Assignment is an assignment of a published schedule as the judgement needs it: who, which shift, its window.
// Cancelled is true when the calendar cancelled the shift: nobody is expected.
type Assignment struct {
	Key
	Site        shared.SiteCode
	From, To    shared.LocalDate // the period of the schedule
	Day         shared.LocalDate // the local day the shift starts on, in the zone of the site
	Start, End  time.Time
	ShiftCancel bool
}

// Row is the adherence of one assignment of a published schedule.
type Row struct {
	Key
	Site         shared.SiteCode
	From, To     shared.LocalDate
	Day          shared.LocalDate
	Start, End   time.Time
	Status       Status
	StartedAt    *time.Time
	EndedAt      *time.Time
	MinutesLate  int
	MinutesEarly int
	EvaluatedAt  time.Time
	// Version is one on creation and grows by one with every change of what the row says.
	Version int64
	// LastMissed is the status last announced through ScheduleAdherenceMissed, empty when none was.
	LastMissed Status
}

// Influences reports whether an attendance fact at t can move the verdict on the window start..end: a start counts
// from StartLead before the window starts, an end up to MaxPairSpan after the window ends.
func Influences(start, end, t time.Time) bool {
	return !t.Before(start.Add(-StartLead())) && !t.After(end.Add(MaxPairSpan()))
}

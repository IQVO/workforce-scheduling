package adherence

import (
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Record is one attendance fact as the consumer stores it: the CloudEvents id, the associate, the site (empty when
// the producer omitted it: the fact is kept and counted, never matched), the kind and the instant the producer
// stamped (UTC, microseconds).
type Record struct {
	ID        string
	Associate shared.AssociateId
	Site      shared.SiteCode
	Kind      Kind
	At        time.Time
}

// Matched reports whether the fact names a site, so it can feed the adherence of an assignment.
func (r Record) Matched() bool { return r.Site != "" }

// Attendance is the fact as the judgement reads it.
func (r Record) Attendance() Attendance {
	return Attendance{ID: r.ID, Associate: r.Associate, Kind: r.Kind, At: r.At}
}

// Normalised returns the record with the instant in UTC and cut to microseconds, the precision of the store.
func (r Record) Normalised() Record {
	r.At = r.At.UTC().Truncate(time.Microsecond)
	return r
}

// Validate checks the record against the contract of the producer and the clock of the service: a real id, a valid
// associate, a known kind, a site that is empty or valid, an instant that is not the zero instant and not more than
// MaxFutureSkew ahead of now. A failure wraps ErrInvalidAttendance.
func (r Record) Validate(now time.Time) error {
	bad := func(why string) error { return fmt.Errorf("%w: %s", ErrInvalidAttendance, why) }
	if r.ID == "" {
		return bad("the CloudEvents id is empty")
	}
	if len(r.ID) > 256 {
		return bad("the CloudEvents id is longer than 256 bytes")
	}
	if !r.Associate.Valid() {
		return bad("the associate id is not a valid id")
	}
	if !r.Kind.Valid() {
		return bad("the kind is neither started nor ended")
	}
	if r.Site != "" && !r.Site.Valid() {
		return bad("the site code is not a valid code")
	}
	if r.At.IsZero() {
		return bad("the event time is the zero instant")
	}
	if r.At.After(now.Add(MaxFutureSkew())) {
		return bad("the event time is in the future")
	}
	return nil
}

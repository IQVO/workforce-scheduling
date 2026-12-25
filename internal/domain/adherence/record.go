package adherence

import (
	"fmt"
	"strings"
	"time"
	"unicode"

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
// associate (without U+FFFD), a known kind, a site that is empty or valid, an instant that is not the zero instant and
// not more than MaxFutureSkew ahead of now. A failure wraps ErrInvalidAttendance.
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
	if strings.ContainsRune(string(r.Associate), unicode.ReplacementChar) || strings.ContainsRune(string(r.Site), unicode.ReplacementChar) {
		return bad("an id holds U+FFFD, which the reads refuse")
	}
	if r.At.IsZero() {
		return bad("the event time is the zero instant")
	}
	if r.At.After(now.Add(MaxFutureSkew())) {
		return bad("the event time is more than the allowed skew ahead of the clock")
	}
	return nil
}

// Clamped returns the record with an instant ahead of now brought back to now, and whether it was. A fact up to
// MaxFutureSkew ahead of the clock is a skew between two clocks, not a malformed message: it is applied at the instant
// it can be known to have happened by.
func (r Record) Clamped(now time.Time) (Record, bool) {
	if r.At.After(now) {
		r.At = now.UTC().Truncate(time.Microsecond)
		return r, true
	}
	return r, false
}

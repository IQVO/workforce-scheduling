// Package system holds the outbound adapters that talk to the host itself: the wall clock and
// the identifier generator. Unlike the in-memory twin, this package belongs in a runtime binary.
package system

import (
	"crypto/rand"
	"fmt"
	"io"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// Clock is the real ports.Clock: the wall clock in UTC.
type Clock struct{}

// Now returns the current time in UTC.
func (Clock) Now() time.Time { return time.Now().UTC() }

// IdGenerator is the real ports.IdGenerator: it mints UUIDv7 identifiers (RFC 9562) from the
// clock and a source of random bytes. The zero value is not usable, build one with NewIdGenerator.
type IdGenerator struct {
	clock ports.Clock
	rand  io.Reader
}

// NewIdGenerator returns a generator on the real clock and crypto/rand.
func NewIdGenerator() *IdGenerator { return NewIdGeneratorFrom(Clock{}, rand.Reader) }

// NewIdGeneratorFrom returns a generator on the given clock and source of random bytes.
func NewIdGeneratorFrom(clock ports.Clock, random io.Reader) *IdGenerator {
	return &IdGenerator{clock: clock, rand: random}
}

const (
	uuidBytes      = 16
	timestampBytes = 6
)

// NewScheduledShiftId returns a new canonical lower-case UUIDv7: 48 bits of Unix time in
// milliseconds, the version 7 nibble, 74 random bits and the RFC 4122 variant. Ids minted in
// different milliseconds sort in time order. A source of random bytes that fails makes the
// generator panic, because no id can be minted without entropy and a duplicate must never be
// handed out.
func (g *IdGenerator) NewScheduledShiftId() shared.ScheduledShiftId {
	return shared.ScheduledShiftId(g.uuid7("a scheduled shift id"))
}

// NewTimeOffId returns a new id of a time off request: a canonical lower-case UUIDv7 like the id of a scheduled shift.
func (g *IdGenerator) NewTimeOffId() timeoff.Id { return timeoff.Id(g.uuid7("a time off id")) }

// NewFlexOfferId returns a new id of a flex offer: a canonical lower-case UUIDv7 like the id of a scheduled shift.
func (g *IdGenerator) NewFlexOfferId() flex.Id { return flex.Id(g.uuid7("a flex offer id")) }

func (g *IdGenerator) uuid7(what string) string {
	var b [uuidBytes]byte
	if _, err := io.ReadFull(g.rand, b[timestampBytes:]); err != nil {
		panic(fmt.Sprintf("system: no entropy for %s: %v", what, err))
	}
	ms := uint64(g.clock.Now().UnixMilli())
	for i := 0; i < timestampBytes; i++ {
		b[i] = byte((ms >> (8 * (timestampBytes - 1 - i))) & 0xff)
	}
	b[6] = b[6]&0x0f | 0x70
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

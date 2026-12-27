package memory

import (
	"fmt"
	"sync"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// FixedClock is a ports.Clock a test moves by hand.
type FixedClock struct {
	mu  sync.Mutex
	now time.Time
}

// NewFixedClock returns a clock that reads t until it is moved.
func NewFixedClock(t time.Time) *FixedClock { return &FixedClock{now: t} }

// Now returns the time the clock was set to.
func (c *FixedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Set moves the clock to t.
func (c *FixedClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// Advance moves the clock forward by d.
func (c *FixedClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// SeqIds is a ports.IdGenerator (and a ports.TimeOffIds) that mints 1, 2, 3, ... as lower-case version 7 UUIDs, so a
// test can predict every id.
type SeqIds struct {
	mu      sync.Mutex
	n       int
	timeoff int
	flex    int
}

// NewSeqIds returns a generator whose first id is SeqId(1).
func NewSeqIds() *SeqIds { return &SeqIds{} }

// SeqId returns the n-th id a SeqIds mints.
func SeqId(n int) shared.ScheduledShiftId {
	return shared.ScheduledShiftId(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5d-%012x", n))
}

// NewScheduledShiftId returns the next id.
func (g *SeqIds) NewScheduledShiftId() shared.ScheduledShiftId {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	return SeqId(g.n)
}

// Minted returns how many ids were minted.
func (g *SeqIds) Minted() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.n
}

// SeqTimeOffId returns the n-th id a SeqIds mints for a time off request.
func SeqTimeOffId(n int) timeoff.Id {
	return timeoff.Id(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5e-%012x", n))
}

// NewTimeOffId returns the next id of a time off request, from a count of its own.
func (g *SeqIds) NewTimeOffId() timeoff.Id {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.timeoff++
	return SeqTimeOffId(g.timeoff)
}

// SeqFlexOfferId returns the n-th id a SeqIds mints for a flex offer.
func SeqFlexOfferId(n int) flex.Id {
	return flex.Id(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5f-%012x", n))
}

// NewFlexOfferId returns the next id of a flex offer, from a count of its own.
func (g *SeqIds) NewFlexOfferId() flex.Id {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.flex++
	return SeqFlexOfferId(g.flex)
}

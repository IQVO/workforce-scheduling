package memory

import (
	"fmt"
	"sync"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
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

// SeqIds is a ports.IdGenerator that mints 1, 2, 3, ... as lower-case version 7 UUIDs, so a
// test can predict every id.
type SeqIds struct {
	mu sync.Mutex
	n  int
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

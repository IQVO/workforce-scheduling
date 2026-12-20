// Package memory is the in-memory twin of every outbound port. It exists for tests only: a
// runtime binary never wires it (the architecture fitness test forbids cmd/** from importing
// it) and the fleet runs on real Postgres. It is held to the same repository contract suite as
// the Postgres adapter, so it enforces the same rules: the version guard, the natural key,
// the keyset order and the offset round trip. Its unit of work snapshots the state and
// restores it when the function fails, so rollback is real.
package memory

import (
	"context"
	"sync"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

type patternKey struct{ site, code string }

type state struct {
	patterns map[patternKey]calendar.PatternSnapshot
	shifts   map[string]shiftRow
	events   []calendar.Event
	keys     map[string]repository.IdempotencyRecord
}

func newState() state {
	return state{patterns: map[patternKey]calendar.PatternSnapshot{}, shifts: map[string]shiftRow{}, keys: map[string]repository.IdempotencyRecord{}}
}

// clone copies the maps; the rows are values whose slices are never mutated in place.
func (s state) clone() state {
	c := newState()
	for k, v := range s.patterns {
		c.patterns[k] = v
	}
	for k, v := range s.shifts {
		c.shifts[k] = v
	}
	for k, v := range s.keys {
		c.keys[k] = v
	}
	c.events = append([]calendar.Event(nil), s.events...)
	return c
}

// Store implements every outbound port in memory: the pattern and shift repositories (Patterns,
// Shifts), the unit of work (Do) and the event sink (Append).
type Store struct {
	mu sync.Mutex
	st state
}

// NewStore returns an empty store.
func NewStore() *Store { return &Store{st: newState()} }

type txKey struct{}

// Do implements ports.UnitOfWork: it serialises units of work, joins an open one carried in ctx
// and restores the snapshot taken at the start when fn fails or panics (a panic goes on to the
// caller after the restore).
func (s *Store) Do(ctx context.Context, fn func(ctx context.Context) error) error {
	if ctx.Value(txKey{}) != nil {
		return fn(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.st.clone()
	committed := false
	defer func() {
		if !committed {
			s.st = before
		}
	}()
	if err := fn(context.WithValue(ctx, txKey{}, true)); err != nil {
		return err
	}
	committed = true
	return nil
}

// locked runs f under the store lock unless a unit of work already holds it.
func (s *Store) locked(ctx context.Context, f func()) {
	if ctx.Value(txKey{}) == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	f()
}

// Append implements ports.EventSink: it records the events in order.
func (s *Store) Append(ctx context.Context, events ...calendar.Event) error {
	s.locked(ctx, func() { s.st.events = append(s.st.events, events...) })
	return nil
}

// Appended returns the events appended and committed so far, in order.
func (s *Store) Appended() []calendar.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]calendar.Event(nil), s.st.events...)
}

// EventNames returns the names of the events appended and committed so far, in order.
func (s *Store) EventNames() []string {
	events := s.Appended()
	names := make([]string, 0, len(events))
	for _, e := range events {
		names = append(names, e.EventName())
	}
	return names
}

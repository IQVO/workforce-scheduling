// Package usecases is the application layer of the shift calendar: one Service whose methods are
// the commands and queries on ShiftPattern and ScheduledShift. Every command reads the clock once,
// runs inside one unit of work, loads the aggregate under lock, calls the aggregate, saves it with
// the version it loaded and appends the aggregate's events in the same unit of work. A command the
// aggregate refuses saves nothing and appends nothing. Queries return views, never domain types.
package usecases

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// ErrPatternAlreadyDefined is returned when a pattern is defined with a site and shift code that
// already have one (retired or not): redefine it instead.
var ErrPatternAlreadyDefined = errors.New("a shift pattern with that site and code is already defined")

// Deps are the ports a Service drives.
type Deps struct {
	Patterns ports.PatternRepo
	Shifts   ports.ShiftRepo
	// Rules is read, never written, by the shift commands: the site's maximum shift length narrows
	// what they accept. It is required: a Service without it would silently stop enforcing the policy.
	Rules  ports.RulePolicyRepo
	UoW    ports.UnitOfWork
	Clock  ports.Clock
	Ids    ports.IdGenerator
	Events ports.EventSink
	// Flex closes the open flex offers of a shift the moment it is cancelled, in the same unit of work (ADR 0019). It is
	// optional so that a service without flex offers stays what it was; the composition of both binaries sets it.
	Flex *FlexCloser
}

// Service holds the use cases of the shift calendar.
type Service struct{ d Deps }

// NewService returns a Service over the ports.
func NewService(d Deps) *Service {
	if d.Rules == nil {
		panic("usecases: Deps.Rules is required: the shift commands judge a window against the site's policy")
	}
	return &Service{d: d}
}

// inUnit reads the clock once and runs fn inside one unit of work with that time.
func (s *Service) inUnit(ctx context.Context, fn func(ctx context.Context, now time.Time) error) error {
	now := s.d.Clock.Now()
	return s.d.UoW.Do(ctx, func(ctx context.Context) error { return fn(ctx, now) })
}

// saveShift saves the shift guarded by the version loaded (0 for a new shift) and appends the
// events it raised, both inside the caller's unit of work.
func (s *Service) saveShift(ctx context.Context, sh *calendar.ScheduledShift, loaded int64) error {
	if err := s.d.Shifts.Save(ctx, sh, loaded); err != nil {
		return err
	}
	return s.d.Events.Append(ctx, sh.PullEvents()...)
}

// notFound adds what was asked for to a ports.ErrNotFound; any other error passes through.
func notFound(err error, what string) error {
	if errors.Is(err, ports.ErrNotFound) {
		return fmt.Errorf("%s: %w", what, ports.ErrNotFound)
	}
	return err
}

// Package ports declares the application's outbound ports: the interfaces the use cases drive
// and the outbound adapters (Postgres, the transactional outbox, the system clock, the
// in-memory twin used by tests) implement. The package holds interfaces and the ErrNotFound
// sentinel only; the architecture fitness test enforces interfaces-only here. The value types
// the signatures need live in internal/application/repository, the read DTOs in
// internal/application/views.
package ports

import (
	"context"
	"errors"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrNotFound is the typed miss every Get port returns: the requested pattern or shift does not
// exist. errors.Is is the test; the use cases wrap it with the key that was asked for.
var ErrNotFound = errors.New("ports: not found")

// PatternRepo persists ShiftPattern aggregates by (site, shift code). Inside a UnitOfWork it
// joins the transaction carried in ctx.
type PatternRepo interface {
	// Save inserts the pattern when expectedVersion is 0, else updates it guarded by the version
	// the caller loaded. A stale version, or an insert of a key that exists, is
	// calendar.ErrConcurrentUpdate.
	Save(ctx context.Context, p *calendar.ShiftPattern, expectedVersion int64) error
	// Get returns the pattern, or ErrNotFound.
	Get(ctx context.Context, site shared.SiteCode, code shared.ShiftCode) (*calendar.ShiftPattern, error)
	// GetForUpdate is Get with a row lock held until the unit of work ends.
	GetForUpdate(ctx context.Context, site shared.SiteCode, code shared.ShiftCode) (*calendar.ShiftPattern, error)
	// ListBySite returns the patterns of a site ordered by shift code (bytewise); retired ones
	// only when includeRetired is true. A site with none answers an empty list.
	ListBySite(ctx context.Context, site shared.SiteCode, includeRetired bool) ([]*calendar.ShiftPattern, error)
}

// ShiftRepo persists ScheduledShift aggregates by id. Inside a UnitOfWork it joins the
// transaction carried in ctx. The natural key (site, local date, shift code) is unique across
// every shift, cancelled ones included.
type ShiftRepo interface {
	// Save inserts the shift when expectedVersion is 0, else updates it guarded by the version
	// the caller loaded. A stale version, or an insert of an id that exists, is
	// calendar.ErrConcurrentUpdate; a second shift with the same natural key is
	// calendar.ErrShiftAlreadyScheduled. Pending events are not saved.
	Save(ctx context.Context, s *calendar.ScheduledShift, expectedVersion int64) error
	// Get returns the shift, or ErrNotFound.
	Get(ctx context.Context, id shared.ScheduledShiftId) (*calendar.ScheduledShift, error)
	// GetForUpdate is Get with a row lock held until the unit of work ends.
	GetForUpdate(ctx context.Context, id shared.ScheduledShiftId) (*calendar.ScheduledShift, error)
	// GetByNaturalKey returns the shift of the site on the local date with the code, or ErrNotFound.
	GetByNaturalKey(ctx context.Context, site shared.SiteCode, date shared.LocalDate, code shared.ShiftCode) (*calendar.ScheduledShift, error)
	// List returns at most f.Limit shifts matching the filter, ordered by (date, start instant,
	// id) ascending and strictly after f.After. A non-positive limit is an error.
	List(ctx context.Context, f repository.ShiftFilter) ([]*calendar.ScheduledShift, error)
}

// ProfileRepo persists WorkProfile aggregates by associate id. Inside a UnitOfWork it joins the
// transaction carried in ctx. Associate ids are compared exactly, case included.
type ProfileRepo interface {
	// Save inserts the profile when expectedVersion is 0 (profile.ErrProfileExists when one is stored
	// already), else updates it only when the stored version is expectedVersion, the version the
	// caller read when it loaded the profile; another stored version, or no stored profile, is
	// profile.ErrConcurrentUpdate (the value the calendar returns, shared.ErrConcurrentUpdate). The
	// aggregate's own version plays no part in the guard, so a profile that took several commands
	// since it was loaded is still refused over a row another writer moved. Pending events are not
	// saved, and the instants are stored as given: an adapter keeps at least microseconds.
	Save(ctx context.Context, p *profile.WorkProfile, expectedVersion int64) error
	// Get returns the profile, or ErrNotFound.
	Get(ctx context.Context, id shared.AssociateId) (*profile.WorkProfile, error)
	// GetForUpdate is Get with a row lock held until the unit of work ends.
	GetForUpdate(ctx context.Context, id shared.AssociateId) (*profile.WorkProfile, error)
	// GetMany returns, in one read, the stored profiles among the ids, whole and by associate: an id with no profile,
	// a repeated id and an id no row can hold are not errors and add nothing. It takes no lock.
	GetMany(ctx context.Context, ids []shared.AssociateId) (map[shared.AssociateId]*profile.WorkProfile, error)
	// List returns at most f.Limit profiles matching the filter, ordered by associate id bytewise
	// ascending and strictly after f.After. A filter it cannot serve is
	// repository.ErrInvalidProfileFilter.
	List(ctx context.Context, f repository.ProfileFilter) ([]*profile.WorkProfile, error)
}

// RulePolicyRepo persists WorkRulePolicy aggregates by site. Inside a UnitOfWork it joins the
// transaction carried in ctx. Sites are compared exactly, case included.
type RulePolicyRepo interface {
	// Save inserts the policy when expectedVersion is 0 (rules.ErrPolicyExists when one is stored
	// already), else updates it only when the stored version is expectedVersion, the version the
	// caller read when it loaded the policy; another stored version, or no stored policy, is
	// rules.ErrConcurrentUpdate (the value the calendar returns, shared.ErrConcurrentUpdate). The
	// aggregate's own version plays no part in the guard. Pending events are not saved, and the
	// instants are stored as given: an adapter keeps at least microseconds.
	Save(ctx context.Context, p *rules.WorkRulePolicy, expectedVersion int64) error
	// Get returns the policy of the site, or ErrNotFound. It is a plain read: it takes no lock.
	Get(ctx context.Context, site shared.SiteCode) (*rules.WorkRulePolicy, error)
	// GetForUpdate is Get with a row lock held until the unit of work ends.
	GetForUpdate(ctx context.Context, site shared.SiteCode) (*rules.WorkRulePolicy, error)
	// List returns at most f.Limit policies ordered by site bytewise ascending and strictly after
	// f.After. A filter it cannot serve is repository.ErrInvalidRulePolicyFilter.
	List(ctx context.Context, f repository.RulePolicyFilter) ([]*rules.WorkRulePolicy, error)
}

// UnitOfWork runs fn as ONE atomic unit: every port call fn makes with the ctx it is handed
// commits together when fn returns nil, or rolls back together (saved rows and appended events)
// when fn returns an error. The error fn returns is returned unchanged.
type UnitOfWork interface {
	Do(ctx context.Context, fn func(ctx context.Context) error) error
}

// Clock is the service's notion of "now"; the domain never reads a clock.
type Clock interface {
	Now() time.Time
}

// IdGenerator mints scheduled shift ids. Only this context mints them.
type IdGenerator interface {
	NewScheduledShiftId() shared.ScheduledShiftId
}

// EventSink takes the domain events an aggregate raised. The use cases call it inside the unit
// of work, after the save succeeded, so the aggregate and its events commit or roll back
// together (the outbox adapter encodes and stores them).
type EventSink interface {
	Append(ctx context.Context, events ...calendar.Event) error
}

// IdempotencyStore keeps the answers of requests made with an Idempotency-Key for
// repository.IdempotencyWindow. Inside a UnitOfWork it joins the transaction carried in ctx, so an
// answer commits or rolls back with the writes it answers.
type IdempotencyStore interface {
	// Lookup returns the answer stored under key that is still inside the window at now, or
	// found=false (a missing key and an expired one read the same).
	Lookup(ctx context.Context, key string, now time.Time) (rec repository.IdempotencyRecord, found bool, err error)
	// Save stores rec unless the key already holds an answer inside the window at rec.CreatedAt:
	// the first writer wins and a later Save of the same key changes nothing. An expired answer
	// is replaced.
	Save(ctx context.Context, rec repository.IdempotencyRecord) error
	// Purge deletes at most limit answers created strictly before cutoff, oldest first, and returns
	// how many it deleted. A limit below 1 is repository.ErrInvalidPurgeLimit. It is one bounded
	// batch, never one unbounded delete: the caller loops.
	Purge(ctx context.Context, cutoff time.Time, limit int) (int, error)
}

// OutboxRetention deletes the outbox rows that were published long enough ago.
type OutboxRetention interface {
	// PurgePublished deletes at most limit published rows whose publication is strictly before
	// cutoff, oldest first, and returns how many it deleted. A row not yet published is never
	// deleted. A limit below 1 is repository.ErrInvalidPurgeLimit. It is one bounded batch: the caller
	// loops.
	PurgePublished(ctx context.Context, cutoff time.Time, limit int) (int, error)
}

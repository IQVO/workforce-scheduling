package ports

import (
	"context"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// TimeOffRepo persists TimeOffRequest aggregates by id. Inside a UnitOfWork it joins the transaction carried in ctx.
type TimeOffRepo interface {
	// Save inserts the request when expectedVersion is 0 (an id that is stored is timeoff.ErrConcurrentUpdate), else
	// updates it only when the stored version is expectedVersion, the version the caller read when it loaded the request;
	// another stored version, or no stored request, is timeoff.ErrConcurrentUpdate. Pending events are not saved, and the
	// instants are stored as given: an adapter keeps at least microseconds.
	Save(ctx context.Context, r *timeoff.Request, expectedVersion int64) error
	// Get returns the request, or ErrNotFound. It is a plain read: it takes no lock.
	Get(ctx context.Context, id timeoff.Id) (*timeoff.Request, error)
	// GetForUpdate is Get with the row of the request locked until the unit of work ends.
	GetForUpdate(ctx context.Context, id timeoff.Id) (*timeoff.Request, error)
	// List returns at most f.Limit requests matching the filter, ordered by site, associate id and id in byte order,
	// strictly after f.After. A filter it cannot serve is repository.ErrInvalidTimeOffFilter.
	List(ctx context.Context, f repository.TimeOffFilter) ([]*timeoff.Request, error)
}

// TimeOffIds mints the ids of time off requests. Only this context mints them.
type TimeOffIds interface {
	NewTimeOffId() timeoff.Id
}

package main

import (
	"context"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
)

// stubStore and stubUoW are never called: listing the tools runs no handler.
type stubStore struct{}

func (stubStore) Lookup(context.Context, string, time.Time) (repository.IdempotencyRecord, bool, error) {
	return repository.IdempotencyRecord{}, false, nil
}
func (stubStore) Save(context.Context, repository.IdempotencyRecord) error { return nil }
func (stubStore) Purge(context.Context, time.Time, int) (int, error)       { return 0, nil }

type stubUoW struct{}

func (stubUoW) Do(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

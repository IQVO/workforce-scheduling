package memory

import (
	"context"
	"sort"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
)

// Idempotency returns the ports.IdempotencyStore view of the store. It shares the store's unit
// of work: an answer saved inside a unit that fails is rolled back with it.
func (s *Store) Idempotency() *IdempotencyStore { return &IdempotencyStore{s: s} }

// IdempotencyStore is the in-memory ports.IdempotencyStore.
type IdempotencyStore struct{ s *Store }

// Lookup implements ports.IdempotencyStore.
func (i *IdempotencyStore) Lookup(ctx context.Context, key string, now time.Time) (rec repository.IdempotencyRecord, found bool, err error) {
	i.s.locked(ctx, func() {
		rec, found = i.s.st.keys[key]
		if found && rec.Expired(now) {
			rec, found = repository.IdempotencyRecord{}, false
		}
	})
	return rec, found, nil
}

// Save implements ports.IdempotencyStore: the first writer inside the window wins.
func (i *IdempotencyStore) Save(ctx context.Context, rec repository.IdempotencyRecord) error {
	i.s.locked(ctx, func() {
		if old, ok := i.s.st.keys[rec.Key]; ok && !old.Expired(rec.CreatedAt) {
			return
		}
		rec.Body = append([]byte{}, rec.Body...)
		i.s.st.keys[rec.Key] = rec
	})
	return nil
}

// Purge implements ports.IdempotencyStore: oldest first, at most limit rows created before cutoff.
func (i *IdempotencyStore) Purge(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	if limit < 1 {
		return 0, repository.ErrInvalidPurgeLimit
	}
	var n int
	i.s.locked(ctx, func() {
		var old []repository.IdempotencyRecord
		for _, rec := range i.s.st.keys {
			if rec.CreatedAt.Before(cutoff) {
				old = append(old, rec)
			}
		}
		sort.Slice(old, func(a, b int) bool {
			if !old[a].CreatedAt.Equal(old[b].CreatedAt) {
				return old[a].CreatedAt.Before(old[b].CreatedAt)
			}
			return old[a].Key < old[b].Key
		})
		if len(old) > limit {
			old = old[:limit]
		}
		for _, rec := range old {
			delete(i.s.st.keys, rec.Key)
		}
		n = len(old)
	})
	return n, nil
}

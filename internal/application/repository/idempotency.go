package repository

import (
	"errors"
	"time"
)

// ErrInvalidPurgeLimit is returned by a purge asked for fewer than one row.
var ErrInvalidPurgeLimit = errors.New("idempotency purge limit must be at least 1")

// IdempotencyWindow is how long a stored answer stays valid: a request retried under its
// Idempotency-Key within the window is answered from the store, after it the key is free again.
const IdempotencyWindow = 24 * time.Hour

// IdempotencyRecord is the stored answer of a request made with an Idempotency-Key. Fingerprint
// identifies the request (method, path and body) so another request under the same key can be
// told apart; Body holds the encoded answer (headers and payload) the adapter replays byte for
// byte.
type IdempotencyRecord struct {
	Key         string
	Fingerprint string
	Status      int
	ContentType string
	Body        []byte
	CreatedAt   time.Time
}

// Expired reports whether the record is older than the idempotency window at now.
func (r IdempotencyRecord) Expired(now time.Time) bool {
	return !r.CreatedAt.After(now.Add(-IdempotencyWindow))
}

package repocontract

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
)

// RunIdempotencyContract runs the contract of ports.IdempotencyStore: a miss, a round trip, the
// first writer winning, the 24 hour window on both reads and writes, and an answer that commits
// or rolls back with the unit of work it was saved in.
func RunIdempotencyContract(t *testing.T, f Factory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Env){
		"idempotency-miss": idemMiss, "idempotency-round-trip": idemRoundTrip, "idempotency-first-writer-wins": idemFirstWriterWins,
		"idempotency-window-on-read": idemWindowOnRead, "idempotency-expired-is-replaced": idemExpiredIsReplaced,
		"idempotency-rolls-back-with-the-unit": idemRollsBack, "idempotency-commits-with-the-unit": idemCommits,
		"idempotency-empty-body":                     idemEmptyBody,
		"idempotency-purge-removes-only-the-expired": idemPurgeOnlyExpired, "idempotency-purge-keeps-the-boundary": idemPurgeBoundary,
		"idempotency-purge-is-bounded-and-oldest-first": idemPurgeBounded, "idempotency-purge-refuses-a-bad-limit": idemPurgeBadLimit,
		"idempotency-purge-rolls-back-with-the-unit": idemPurgeRollsBack,
	} {
		t.Run(name, func(t *testing.T) { fn(t, f(t)) })
	}
}

func idemRecord(key, fingerprint string, status int, body string, at time.Time) repository.IdempotencyRecord {
	return repository.IdempotencyRecord{Key: key, Fingerprint: fingerprint, Status: status, ContentType: "application/json", Body: []byte(body), CreatedAt: at}
}

func idemMiss(t *testing.T, e Env) {
	if _, found, err := e.Idempotency.Lookup(context.Background(), "nobody", created); err != nil || found {
		t.Fatalf("lookup of a key never saved = found %v, err %v", found, err)
	}
}

func idemRoundTrip(t *testing.T, e Env) {
	ctx := context.Background()
	want := idemRecord("k1", "fp-1", 201, `{"a":1}`, created)
	must(t, e.Idempotency.Save(ctx, want))
	got, found, err := e.Idempotency.Lookup(ctx, "k1", created.Add(time.Minute))
	must(t, err)
	if !found || got.Key != want.Key || got.Fingerprint != want.Fingerprint || got.Status != 201 || got.ContentType != want.ContentType ||
		!bytes.Equal(got.Body, want.Body) || !got.CreatedAt.Equal(want.CreatedAt) {
		t.Fatalf("round trip = %+v (found %v), want %+v", got, found, want)
	}
}

func idemFirstWriterWins(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.Idempotency.Save(ctx, idemRecord("k1", "first", 201, "one", created)))
	must(t, e.Idempotency.Save(ctx, idemRecord("k1", "second", 409, "two", created.Add(time.Hour))))
	got, found, err := e.Idempotency.Lookup(ctx, "k1", created.Add(2*time.Hour))
	must(t, err)
	if !found || got.Fingerprint != "first" || got.Status != 201 || string(got.Body) != "one" {
		t.Fatalf("after a second save the answer = %+v (found %v), want the first writer's", got, found)
	}
}

func idemWindowOnRead(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.Idempotency.Save(ctx, idemRecord("k1", "fp", 201, "x", created)))
	if _, found, err := e.Idempotency.Lookup(ctx, "k1", created.Add(repository.IdempotencyWindow-time.Second)); err != nil || !found {
		t.Fatalf("a second before the window ends: found %v, err %v", found, err)
	}
	if _, found, err := e.Idempotency.Lookup(ctx, "k1", created.Add(repository.IdempotencyWindow)); err != nil || found {
		t.Fatalf("at exactly the window: found %v, err %v; want absent", found, err)
	}
}

func idemExpiredIsReplaced(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.Idempotency.Save(ctx, idemRecord("k1", "old", 201, "old", created)))
	later := created.Add(repository.IdempotencyWindow + time.Minute)
	must(t, e.Idempotency.Save(ctx, idemRecord("k1", "new", 200, "new", later)))
	got, found, err := e.Idempotency.Lookup(ctx, "k1", later)
	must(t, err)
	if !found || got.Fingerprint != "new" || string(got.Body) != "new" {
		t.Fatalf("after the window the next writer's answer = %+v (found %v)", got, found)
	}
}

func idemRollsBack(t *testing.T, e Env) {
	ctx := context.Background()
	boom := errors.New("boom")
	err := e.UoW.Do(ctx, func(ctx context.Context) error {
		must(t, e.Idempotency.Save(ctx, idemRecord("k1", "fp", 201, "x", created)))
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("unit error = %v", err)
	}
	if _, found, err := e.Idempotency.Lookup(ctx, "k1", created); err != nil || found {
		t.Fatalf("an answer saved in a failed unit survived: found %v, err %v", found, err)
	}
}

func idemCommits(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.UoW.Do(ctx, func(ctx context.Context) error {
		must(t, e.Idempotency.Save(ctx, idemRecord("k1", "fp", 201, "x", created)))
		if _, found, err := e.Idempotency.Lookup(ctx, "k1", created); err != nil || !found {
			t.Fatalf("the unit does not read its own answer: found %v, err %v", found, err)
		}
		return nil
	}))
	if _, found, err := e.Idempotency.Lookup(ctx, "k1", created); err != nil || !found {
		t.Fatalf("a committed answer is gone: found %v, err %v", found, err)
	}
}

func idemEmptyBody(t *testing.T, e Env) {
	ctx := context.Background()
	rec := idemRecord("k1", "fp", 204, "", created)
	rec.Body = nil
	must(t, e.Idempotency.Save(ctx, rec))
	got, found, err := e.Idempotency.Lookup(ctx, "k1", created)
	must(t, err)
	if !found || len(got.Body) != 0 {
		t.Fatalf("empty body round trip = %+v (found %v)", got, found)
	}
}

// seenAt reads the key as a request made a minute after the row was written would: inside the
// window, so only a purge can have removed it.
func seenAt(t *testing.T, e Env, key string, at time.Time) bool {
	t.Helper()
	_, found, err := e.Idempotency.Lookup(context.Background(), key, at.Add(time.Minute))
	must(t, err)
	return found
}

// Rows written 25 hours, 23 hours and 0 hours before "now": a purge of everything older than the
// window removes the first and only the first.
func idemPurgeOnlyExpired(t *testing.T, e Env) {
	ctx := context.Background()
	now := created.Add(100 * time.Hour)
	at := map[string]time.Time{"old": now.Add(-25 * time.Hour), "recent": now.Add(-23 * time.Hour), "new": now}
	for key, when := range at {
		must(t, e.Idempotency.Save(ctx, idemRecord(key, "fp-"+key, 201, key, when)))
	}
	cutoff := now.Add(-repository.IdempotencyWindow)
	n, err := e.Idempotency.Purge(ctx, cutoff, 100)
	must(t, err)
	oldKept, recentKept, newKept := seenAt(t, e, "old", at["old"]), seenAt(t, e, "recent", at["recent"]), seenAt(t, e, "new", at["new"])
	if n != 1 || oldKept || !recentKept || !newKept {
		t.Fatalf("purged %d; old kept=%v recent kept=%v new kept=%v, want 1 and only the 25 hour row gone", n, oldKept, recentKept, newKept)
	}
	if again, err := e.Idempotency.Purge(ctx, cutoff, 100); err != nil || again != 0 {
		t.Fatalf("a second purge removed %d rows, err %v", again, err)
	}
}

// A row created exactly at the cutoff is not older than it.
func idemPurgeBoundary(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.Idempotency.Save(ctx, idemRecord("edge", "fp", 201, "x", created)))
	if n, err := e.Idempotency.Purge(ctx, created, 10); err != nil || n != 0 {
		t.Fatalf("purge at the row's own instant = %d, %v; want 0", n, err)
	}
	if n, err := e.Idempotency.Purge(ctx, created.Add(time.Microsecond), 10); err != nil || n != 1 {
		t.Fatalf("purge a microsecond later = %d, %v; want 1", n, err)
	}
}

// A batch is bounded by its limit and takes the oldest rows first.
func idemPurgeBounded(t *testing.T, e Env) {
	ctx := context.Background()
	hours := map[string]time.Duration{"k3": 3, "k1": 5, "k2": 4, "k5": 1, "k4": 2} // saved out of age order on purpose
	for k, h := range hours {
		must(t, e.Idempotency.Save(ctx, idemRecord(k, "fp", 201, k, created.Add(-h*time.Hour))))
	}
	n, err := e.Idempotency.Purge(ctx, created, 2)
	must(t, err)
	k1, k2, k3 := seenAt(t, e, "k1", created.Add(-5*time.Hour)), seenAt(t, e, "k2", created.Add(-4*time.Hour)), seenAt(t, e, "k3", created.Add(-3*time.Hour))
	if n != 2 || k1 || k2 || !k3 {
		t.Fatalf("a batch of 2 removed %d rows (k1 kept %v, k2 kept %v, k3 kept %v); want the two oldest only", n, k1, k2, k3)
	}
	if n, err = e.Idempotency.Purge(ctx, created, 10); err != nil || n != 3 {
		t.Fatalf("the rest = %d, %v; want 3", n, err)
	}
}

func idemPurgeBadLimit(t *testing.T, e Env) {
	for _, limit := range []int{0, -1} {
		if _, err := e.Idempotency.Purge(context.Background(), created, limit); !errors.Is(err, repository.ErrInvalidPurgeLimit) {
			t.Fatalf("limit %d: error = %v, want ErrInvalidPurgeLimit", limit, err)
		}
	}
}

// A purge inside a unit of work that fails deletes nothing.
func idemPurgeRollsBack(t *testing.T, e Env) {
	ctx := context.Background()
	must(t, e.Idempotency.Save(ctx, idemRecord("keep", "fp", 201, "x", created)))
	boom := errors.New("boom")
	err := e.UoW.Do(ctx, func(ctx context.Context) error {
		if n, err := e.Idempotency.Purge(ctx, created.Add(time.Hour), 10); err != nil || n != 1 {
			t.Fatalf("purge in the unit = %d, %v", n, err)
		}
		return boom
	})
	if !errors.Is(err, boom) || !seenAt(t, e, "keep", created) {
		t.Fatalf("the purge of a failed unit was kept: err %v", err)
	}
}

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
		"idempotency-empty-body": idemEmptyBody,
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

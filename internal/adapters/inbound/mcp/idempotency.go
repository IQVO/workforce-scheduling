package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
)

// maxIdempotencyKeyLen is the longest accepted idempotency_key (the REST Idempotency-Key bound).
const maxIdempotencyKeyLen = 128

// validIdempotencyKey reports whether key is 1-128 printable ASCII characters.
func validIdempotencyKey(key string) bool {
	if len(key) == 0 || len(key) > maxIdempotencyKeyLen {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

// checkKey is the check of the key of a call: required, and 1 to 128 printable ASCII characters.
func checkKey(key string) error {
	if key == "" {
		return errKeyRequired
	}
	if !validIdempotencyKey(key) {
		return errKeyInvalid
	}
	return nil
}

// IdempotencyDeps are the ports of the idempotency guard of the write tool: the REST Idempotency-Key middleware over the
// same store. The key is REQUIRED, the tool runs in the same unit of work as the stored answer, so the schedule, its
// events and the key commit or roll back together.
type IdempotencyDeps struct {
	UoW   ports.UnitOfWork
	Store ports.IdempotencyStore
	Clock ports.Clock
}

// The outcomes that end the unit of work early. Both roll the unit back; neither is a failure.
var (
	// errDiscard: a FINAL refusal (stored on its own afterwards) or a lost race (the winner's answer is replayed).
	errDiscard = errors.New("discard the tool's work")
	// errReleased: a RETRYABLE refusal or a failure; nothing is ever stored and the key is free again.
	errReleased = errors.New("release the key; the answer is not stored")
)

// storedOK is the status of a stored success; a stored refusal has the status of its REST problem.
const storedOK = 200

type storedRefusal struct {
	Slug   string `json:"slug"`
	Detail string `json:"detail"`
}

// storageKey is the key a call is stored under: the key of the caller hashed with the tool, so the keys of this surface
// never meet the keys of the REST API (1 to 128 characters, as the table wants).
func storageKey(tool, key string) string {
	sum := sha256.Sum256([]byte(tool + "\n" + key))
	return "mcp:" + hex.EncodeToString(sum[:])
}

// fingerprint identifies a call: the tool and its business arguments, without the key and the attribution (the same
// logical publication retried by another agent id still replays).
func fingerprint(tool string, args ...string) string {
	canon, _ := json.Marshal(args) // strings cannot fail
	sum := sha256.Sum256(append([]byte("MCP "+tool+"\n"), canon...))
	return hex.EncodeToString(sum[:])
}

// attempt is what one pass decided.
type attempt[Out any] struct {
	stored  *repository.IdempotencyRecord // replay this
	refusal error                         // the tool refused
	out     Out
	kept    bool // out was stored as the answer of the key
}

// keyed runs fn exactly once per key (the REST middleware, for a tool):
//
//   - a success commits with its key row and a replay returns it (replayed true);
//   - a FINAL refusal rolls the tool's writes back and is stored on its own, so the same key and arguments replay it;
//   - a RETRYABLE refusal and any other error roll everything back and are never stored: the key can retry the work;
//   - the same key with other arguments is idempotency-key-reused;
//   - racing calls with one key all try to store, the primary key keeps the first writer, the loser rolls its work back
//     and replays the winner's answer; before an unstored refusal is answered the key is read again, so an in-flight
//     duplicate replays the original's answer instead of its own refusal.
func keyed[Out any](ctx context.Context, d IdempotencyDeps, key, fp string, fn func(context.Context) (Out, error)) (out Out, replayed bool, err error) {
	if err := checkKey(key); err != nil {
		return out, false, err
	}
	k := storageKey("publish_work_schedule", key)
	var res attempt[Out]
	err = d.UoW.Do(ctx, func(ctx context.Context) error { return pass(ctx, d, k, fp, fn, &res) })
	if err != nil && !errors.Is(err, errDiscard) && !errors.Is(err, errReleased) {
		return out, false, err
	}
	if res.stored == nil && !res.kept && res.refusal != nil {
		finishRefusal(ctx, d, k, fp, &res)
	}
	if res.stored != nil {
		out, err = replay[Out](*res.stored, fp)
		return out, true, err
	}
	if res.refusal != nil {
		return out, false, res.refusal
	}
	return res.out, false, nil
}

// pass is one pass inside the unit of work.
func pass[Out any](ctx context.Context, d IdempotencyDeps, k, fp string, fn func(context.Context) (Out, error), res *attempt[Out]) error {
	rec, found, err := d.Store.Lookup(ctx, k, d.Clock.Now())
	if err != nil {
		return err
	}
	if found {
		res.stored = &rec
		return nil
	}
	out, err := fn(ctx)
	if err != nil {
		res.refusal = err
		if replayOf(err) == replayFinal {
			return errDiscard
		}
		return errReleased
	}
	res.out = out
	return keep(ctx, d, k, fp, storedOK, out, res)
}

// keep stores body as the answer of the key and re-reads the winner; when another call won, the pass replays it and
// discards ours.
func keep[Out any](ctx context.Context, d IdempotencyDeps, k, fp string, status int, body any, res *attempt[Out]) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("store the answer of a call: %w", err)
	}
	at := d.Clock.Now().UTC().Truncate(time.Microsecond)
	rec := repository.IdempotencyRecord{Key: k, Fingerprint: fp, Status: status, ContentType: "application/json", Body: raw, CreatedAt: at}
	if err := d.Store.Save(ctx, rec); err != nil {
		return err
	}
	got, found, err := d.Store.Lookup(ctx, k, at)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("idempotency record has no readable outcome")
	}
	if got.Fingerprint != rec.Fingerprint || got.Status != rec.Status || string(got.Body) != string(rec.Body) || !got.CreatedAt.Equal(rec.CreatedAt) {
		res.stored, res.refusal = &got, nil
		return errDiscard
	}
	res.kept = true
	return nil
}

// finishRefusal runs after the unit rolled back: a FINAL refusal is stored in a unit of its own, a RETRYABLE one only
// re-reads the key. A failure to store is not surfaced: the caller still gets the truthful refusal.
func finishRefusal[Out any](ctx context.Context, d IdempotencyDeps, k, fp string, res *attempt[Out]) {
	if replayOf(res.refusal) == replayFinal {
		te := mapError(res.refusal)
		status := 422
		if e, ok := entryFor(res.refusal); ok {
			status = e.status
		}
		_ = d.UoW.Do(ctx, func(ctx context.Context) error {
			return keep(ctx, d, k, fp, status, storedRefusal{Slug: te.slug, Detail: te.detail}, res)
		})
		return
	}
	if rec, found, err := d.Store.Lookup(ctx, k, d.Clock.Now()); err == nil && found {
		res.stored = &rec
	}
}

// replay answers a stored record: its answer when the fingerprint matches, idempotency-key-reused when it does not.
func replay[Out any](rec repository.IdempotencyRecord, fp string) (out Out, err error) {
	if rec.Fingerprint != fp {
		return out, errKeyReused
	}
	if rec.Status != storedOK {
		var r storedRefusal
		if err := json.Unmarshal(rec.Body, &r); err != nil {
			return out, fmt.Errorf("replay a stored refusal: %w", err)
		}
		return out, toolError(r.Slug, r.Detail)
	}
	if err := json.Unmarshal(rec.Body, &out); err != nil {
		return out, fmt.Errorf("replay a stored answer: %w", err)
	}
	return out, nil
}

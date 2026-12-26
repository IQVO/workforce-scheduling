package http

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
)

// IdempotencyKeyHeader is the request header a caller must supply on every POST and PUT.
const IdempotencyKeyHeader = "Idempotency-Key"

// IdempotencyReplayedHeader is set to "true" on a response replayed from the stored answer of an
// earlier request with the same key, and only then.
const IdempotencyReplayedHeader = "Idempotency-Replayed"

// maxIdempotencyKeyLen is the longest accepted Idempotency-Key.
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

// errDiscard rolls the unit of work back without being a failure; a FINAL 4xx takes it, and the
// answer is stored on its own after the rollback.
var errDiscard = errors.New("discard the handler's work")

// errReleased also rolls the unit of work back and nothing is ever stored: a RETRYABLE (or
// unclassified) refusal or a 5xx. The key is free again, so the same request executes anew.
var errReleased = errors.New("release the key; the answer is not stored")

var errMissingOutcome = errors.New("idempotency record has no readable outcome")

// verdict decides what the middleware does with a captured answer: nil commits it with its key row
// (a 2xx answer, and an OUTCOME refusal whose writes must stay), errDiscard rolls the work back and
// stores the refusal on its own (a FINAL 4xx), errReleased rolls back and stores nothing (a
// RETRYABLE or unclassified refusal, any 5xx). It is the one place the class is read.
func verdict(c *capture) error {
	switch {
	case c.code < http.StatusBadRequest:
		return nil
	case c.code >= http.StatusInternalServerError:
		return errReleased
	}
	switch c.class {
	case replayOutcome:
		return nil
	case replayFinal:
		return errDiscard
	}
	return errReleased
}

// idempotency is the Idempotency-Key middleware over ports.IdempotencyStore. A 2xx answer and a
// FINAL or OUTCOME refusal are stored and replayed with Idempotency-Replayed: true; a RETRYABLE
// refusal, like a 5xx or a panic, is not stored and the key is released; the same key with another
// method, path, query or body is 409 idempotency-key-reused.
//
// The handler runs inside ONE unit of work together with the lookup and, for a success, the store of
// the answer, so the aggregate, its events and the key commit or roll back together (the use cases'
// own Do joins). A FINAL 4xx or any 5xx rolls the unit back; the FINAL answer is stored afterwards in
// a unit of its own. Racing requests with one key all try to store; the primary key keeps the first
// writer, the loser re-reads, rolls its work back and replays the winner's answer. Before answering
// an unstored refusal the middleware re-reads the key, so an in-flight duplicate replays the
// original's answer instead of its own refusal.
type idempotency struct {
	store ports.IdempotencyStore
	uow   ports.UnitOfWork
	now   func() time.Time
}

// attempt is what one pass of the middleware decided.
type attempt struct {
	stored *repository.IdempotencyRecord // replay this
	fresh  *capture                      // or answer with this
	kept   bool                          // fresh was stored as the answer of the key
}

func (m *idempotency) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get(IdempotencyKeyHeader)
		if key == "" {
			writeProblem(w, r, idempotencyKeyRequired, "send an Idempotency-Key header with a unique value per logical request")
			return
		}
		if !validIdempotencyKey(key) {
			writeProblem(w, r, idempotencyKeyInvalid, "the Idempotency-Key header must be 1 to 128 printable ASCII characters")
			return
		}
		fp, err := fingerprint(r)
		if err != nil {
			writeError(w, r, err)
			return
		}
		var res attempt
		err = m.uow.Do(r.Context(), func(ctx context.Context) error { return m.joined(ctx, r, key, fp, next, &res) })
		if err != nil && !errors.Is(err, errDiscard) && !errors.Is(err, errReleased) {
			writeError(w, r, err)
			return
		}
		m.finish(w, r, key, fp, &res)
	})
}

// joined is one pass inside the unit of work.
func (m *idempotency) joined(ctx context.Context, r *http.Request, key, fp string, next http.Handler, res *attempt) error {
	rec, found, err := m.store.Lookup(ctx, key, m.now())
	if err != nil {
		return err
	}
	if found {
		res.stored = &rec
		return nil
	}
	c := serveCaptured(next, r.WithContext(ctx))
	res.fresh = c
	if v := verdict(c); v != nil {
		return v
	}
	// A 2xx answer, and an OUTCOME refusal: the handler's writes commit together with the key row.
	return m.keep(ctx, key, fp, c, res)
}

// keep stores c as the answer of key and re-reads the winner; when another request won, the pass
// replays it and (inside a unit of work) discards ours.
func (m *idempotency) keep(ctx context.Context, key, fp string, c *capture, res *attempt) error {
	at := m.now().UTC().Truncate(time.Microsecond)
	rec := c.record(key, fp, at)
	if err := m.store.Save(ctx, rec); err != nil {
		return err
	}
	got, found, err := m.store.Lookup(ctx, key, at)
	if err != nil {
		return err
	}
	if !found {
		return errMissingOutcome
	}
	if !sameRecord(got, rec) {
		res.stored, res.fresh = &got, nil
		return errDiscard
	}
	res.kept = true
	return nil
}

// finish answers from the pass: a stored answer is replayed, a 5xx and a RETRYABLE refusal are
// flushed as is with the key free (after a re-read of the key), and a FINAL 4xx is stored on its own
// first (its work was rolled back).
func (m *idempotency) finish(w http.ResponseWriter, r *http.Request, key, fp string, res *attempt) {
	if res.stored == nil && !res.kept && res.fresh != nil {
		switch verdict(res.fresh) {
		case errDiscard:
			m.keep4xx(r.Context(), key, fp, res)
		case errReleased:
			m.reread(r.Context(), key, res)
		}
	}
	if res.stored != nil {
		replay(w, r, res.stored, fp)
		return
	}
	res.fresh.flush(w)
}

// reread looks the key up before an unstored refusal is answered: an in-flight duplicate whose
// original has committed meanwhile replays the original's answer.
func (m *idempotency) reread(ctx context.Context, key string, res *attempt) {
	rec, found, err := m.store.Lookup(ctx, key, m.now())
	if err == nil && found {
		res.stored = &rec
	}
}

// keep4xx stores a client-error answer in a unit of its own, outside the discarded one. A failure
// to store is logged, never surfaced: the client still gets the truthful 4xx.
func (m *idempotency) keep4xx(ctx context.Context, key, fp string, res *attempt) {
	err := m.uow.Do(ctx, func(ctx context.Context) error { return m.keep(ctx, key, fp, res.fresh, res) })
	if err != nil && !errors.Is(err, errDiscard) {
		slog.WarnContext(ctx, "idempotency: could not store a client-error answer", "error", logReplacer.Replace(errdesc.Describe(err)))
	}
}

// replay answers a stored record, or 409 when the key belongs to another request.
func replay(w http.ResponseWriter, r *http.Request, rec *repository.IdempotencyRecord, fp string) {
	if rec.Fingerprint != fp {
		writeProblem(w, r, idempotencyKeyReused, "the Idempotency-Key was used with a different request (method, path, query or body)")
		return
	}
	var env envelope
	if err := json.Unmarshal(rec.Body, &env); err != nil {
		writeError(w, r, errMissingOutcome)
		return
	}
	for k, vs := range env.Headers {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.Header().Set(IdempotencyReplayedHeader, "true")
	w.WriteHeader(rec.Status)
	_, _ = w.Write(env.Body)
}

// fingerprint identifies the request: method, path, query and body.
func fingerprint(r *http.Request) (string, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	_ = r.Body.Close()
	if err != nil {
		return "", errMalformedRequest
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	sum := sha256.Sum256(append([]byte(r.Method+" "+r.URL.EscapedPath()+"?"+r.URL.RawQuery+"\n"), body...))
	return hex.EncodeToString(sum[:]), nil
}

// sameRecord reports whether two records are the very answer one request saved.
func sameRecord(a, b repository.IdempotencyRecord) bool {
	return a.Fingerprint == b.Fingerprint && a.Status == b.Status && bytes.Equal(a.Body, b.Body) && a.CreatedAt.Equal(b.CreatedAt)
}

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

var errBoom = errors.New("boom: pq: password authentication failed")

// scriptedStore is the idempotency store of a test that moves another call into the gaps of the guard: the rival answers
// from the Nth Lookup on (another call committed in between), and a Save or a Lookup can fail.
type scriptedStore struct {
	ports.IdempotencyStore
	lookups   int
	rivalFrom int // the Lookup (1-based) from which the rival record is the stored answer; 0 = never
	rival     repository.IdempotencyRecord
	saveErr   error
	lookupErr error
	saved     []repository.IdempotencyRecord
}

func (s *scriptedStore) Lookup(ctx context.Context, key string, now time.Time) (repository.IdempotencyRecord, bool, error) {
	s.lookups++
	if s.lookupErr != nil {
		return repository.IdempotencyRecord{}, false, s.lookupErr
	}
	if s.rivalFrom > 0 && s.lookups >= s.rivalFrom {
		rec := s.rival
		rec.Key = key
		return rec, true, nil
	}
	return s.IdempotencyStore.Lookup(ctx, key, now)
}

func (s *scriptedStore) Save(ctx context.Context, rec repository.IdempotencyRecord) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saved = append(s.saved, rec)
	return s.IdempotencyStore.Save(ctx, rec)
}

type answer struct{ N int }

func guard(t *testing.T) (IdempotencyDeps, *memory.Store, *scriptedStore) {
	t.Helper()
	store := memory.NewStore()
	ss := &scriptedStore{IdempotencyStore: store.Idempotency()}
	return IdempotencyDeps{UoW: store, Store: ss, Clock: memory.NewFixedClock(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))}, store, ss
}

func rivalOf(fp string, status int, body any) repository.IdempotencyRecord {
	raw, _ := json.Marshal(body)
	return repository.IdempotencyRecord{Fingerprint: fp, Status: status, ContentType: "application/json", Body: raw, CreatedAt: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)}
}

func TestKeyedARaceLostOnTheStoreReplaysTheWinnerAndDiscardsItsOwnWork(t *testing.T) {
	d, _, ss := guard(t)
	ss.rivalFrom = 2 // the pass finds nothing, runs, saves and reads the key again: another call has won it
	ss.rival = rivalOf("fp", storedOK, answer{N: 7})
	ran := 0
	out, replayed, err := keyed(context.Background(), d, "k", "fp", func(context.Context) (answer, error) { ran++; return answer{N: 1}, nil })
	if err != nil || !replayed || out.N != 7 || ran != 1 {
		t.Fatalf("out %+v replayed %v err %v ran %d, want the winner's answer", out, replayed, err, ran)
	}
}

func TestKeyedARetryableRefusalReReadsTheKeyAndReplaysAnOriginalThatCommittedMeanwhile(t *testing.T) {
	d, _, ss := guard(t)
	ss.rivalFrom = 2 // the re-read after the refusal finds the original's answer
	ss.rival = rivalOf("fp", storedOK, answer{N: 9})
	out, replayed, err := keyed(context.Background(), d, "k", "fp", func(context.Context) (answer, error) { return answer{}, schedule.ErrNotPublishable })
	if err != nil || !replayed || out.N != 9 {
		t.Fatalf("out %+v replayed %v err %v, want the original's stored answer", out, replayed, err)
	}
	// With another body the same re-read is a reuse.
	d, _, ss = guard(t)
	ss.rivalFrom, ss.rival = 2, rivalOf("another", storedOK, answer{N: 9})
	if _, _, err := keyed(context.Background(), d, "k", "fp", func(context.Context) (answer, error) { return answer{}, schedule.ErrNotPublishable }); !errors.Is(err, errKeyReused) {
		t.Fatalf("err = %v, want the key reused", err)
	}
}

func TestKeyedAFinalRefusalOfALostRaceReplaysTheWinner(t *testing.T) {
	d, _, ss := guard(t)
	ss.rivalFrom = 2 // the refusal is stored in a unit of its own; the key is already held by the original's success
	ss.rival = rivalOf("fp", storedOK, answer{N: 3})
	out, replayed, err := keyed(context.Background(), d, "k", "fp", func(context.Context) (answer, error) { return answer{}, schedule.ErrAlreadyPublished })
	if err != nil || !replayed || out.N != 3 {
		t.Fatalf("out %+v replayed %v err %v", out, replayed, err)
	}
}

func TestKeyedAFinalRefusalIsStoredWithTheStatusOfItsRESTProblem(t *testing.T) {
	d, store, ss := guard(t)
	_, replayed, err := keyed(context.Background(), d, "k", "fp", func(ctx context.Context) (answer, error) {
		return answer{}, schedule.ErrAlreadyPublished
	})
	var te *toolErr
	if replayed || !errors.Is(err, schedule.ErrAlreadyPublished) || errors.As(err, &te) {
		t.Fatalf("first answer: replayed %v err %v", replayed, err)
	}
	if len(ss.saved) != 1 || ss.saved[0].Status != 409 || ss.saved[0].Fingerprint != "fp" || ss.saved[0].Key != storageKey("publish_work_schedule", "k") {
		t.Fatalf("stored = %+v", ss.saved)
	}
	var body storedRefusal
	if err := json.Unmarshal(ss.saved[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Slug != "schedule-already-published" || body.Detail == "" {
		t.Fatalf("stored body = %+v", body)
	}
	_, replayed, err = keyed(context.Background(), d, "k", "fp", func(context.Context) (answer, error) { t.Fatal("ran twice"); return answer{}, nil })
	if !replayed || mapError(err).slug != "schedule-already-published" {
		t.Fatalf("replay: %v %v", replayed, err)
	}
	_ = store
}

func TestKeyedAFailureOfTheStoreIsNotAnAnswer(t *testing.T) {
	for name, set := range map[string]func(*scriptedStore){
		"the first lookup": func(s *scriptedStore) { s.lookupErr = errBoom },
		"the save":         func(s *scriptedStore) { s.saveErr = errBoom },
	} {
		d, _, ss := guard(t)
		set(ss)
		_, replayed, err := keyed(context.Background(), d, "k", "fp", func(context.Context) (answer, error) { return answer{N: 1}, nil })
		if replayed || !errors.Is(err, errBoom) {
			t.Errorf("%s: replayed %v err %v", name, replayed, err)
		}
		if mapError(err).slug != "internal-error" {
			t.Errorf("%s: %+v", name, mapError(err))
		}
	}
}

func TestKeyedAnUnclassifiedErrorIsReleasedNotStored(t *testing.T) {
	d, _, ss := guard(t)
	_, replayed, err := keyed(context.Background(), d, "k", "fp", func(context.Context) (answer, error) { return answer{}, errBoom })
	if replayed || !errors.Is(err, errBoom) || len(ss.saved) != 0 {
		t.Fatalf("replayed %v err %v saved %d", replayed, err, len(ss.saved))
	}
	out, replayed, err := keyed(context.Background(), d, "k", "fp", func(context.Context) (answer, error) { return answer{N: 5}, nil })
	if err != nil || replayed || out.N != 5 {
		t.Fatalf("the key was not free again: %+v %v %v", out, replayed, err)
	}
}

func TestKeyedAStoredAnswerThatCannotBeReadIsAnErrorNotAnAnswer(t *testing.T) {
	d, _, ss := guard(t)
	ss.rivalFrom = 1
	ss.rival = repository.IdempotencyRecord{Fingerprint: "fp", Status: storedOK, Body: []byte("not json"), CreatedAt: time.Now()}
	if _, replayed, err := keyed[answer](context.Background(), d, "k", "fp", nil); !replayed || err == nil {
		t.Fatalf("replayed %v err %v", replayed, err)
	}
	ss.rival = repository.IdempotencyRecord{Fingerprint: "fp", Status: 409, Body: []byte("not json"), CreatedAt: time.Now()}
	if _, replayed, err := keyed[answer](context.Background(), d, "k", "fp", nil); !replayed || err == nil {
		t.Fatalf("a stored refusal that cannot be read: replayed %v err %v", replayed, err)
	}
}

func TestKeyedChecksTheKeyBeforeAnything(t *testing.T) {
	d, _, ss := guard(t)
	for key, want := range map[string]error{"": errKeyRequired, "a\tb": errKeyInvalid} {
		_, _, err := keyed(context.Background(), d, key, "fp", func(context.Context) (answer, error) { t.Fatal("ran"); return answer{}, nil })
		if !errors.Is(err, want) || ss.lookups != 0 {
			t.Errorf("key %q: err %v lookups %d", key, err, ss.lookups)
		}
	}
}

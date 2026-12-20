//go:build integration

package http_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Two requests that share one Idempotency-Key and differ in their body can both run their handler
// to a 2xx before either stores its answer. Only the writer whose answer the key keeps may commit:
// the other must roll its work back and answer idempotency-key-reused. Without the lost-race check
// both units commit and the key row names only one of them.
func TestTwoBodiesUnderOneKeyCommitOnlyTheWinnersWrites(t *testing.T) {
	ops := newReplayOps(t)
	var barrier sync.WaitGroup
	barrier.Add(2)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		tag := strings.TrimSpace(string(body))
		if err := ops.Write(r.Context(), tag); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		barrier.Done()
		waited := make(chan struct{})
		go func() { barrier.Wait(); close(waited) }()
		select {
		case <-waited:
		case <-time.After(5 * time.Second):
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"tag":"` + tag + `"}`))
	})
	mw := ops.Middleware(t, handler)
	const key = "two-bodies-one-key"
	tags := []string{"alpha", "beta"}
	got := make([]*httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	for i, tag := range tags {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/probe", strings.NewReader(tag))
			req.Header.Set("Idempotency-Key", key)
			rec := httptest.NewRecorder()
			mw.ServeHTTP(rec, req)
			got[i] = rec
		}()
	}
	wg.Wait()
	committed := ops.Committed(t, "alpha") + ops.Committed(t, "beta")
	if committed != 1 {
		t.Fatalf("%d of the two bodies' writes committed under one key; want exactly 1 (answers %d and %d)", committed, got[0].Code, got[1].Code)
	}
	if rows := ops.KeyRows(t, key); rows != 1 {
		t.Fatalf("key rows = %d, want 1", rows)
	}
	won, reused := got[0].Code == http.StatusCreated || got[1].Code == http.StatusCreated, got[0].Code == http.StatusConflict || got[1].Code == http.StatusConflict
	if !won || !reused {
		t.Fatalf("statuses = %d and %d, want one 201 and one 409 idempotency-key-reused", got[0].Code, got[1].Code)
	}
}

// A FINAL refusal rolls back whatever the handler wrote before it refused: the answer is stored on its
// own, the writes are not. The template's FINAL test refuses before writing, so only this one tells
// "store and roll back" from "store and commit".
func TestFinalRefusalRollsBackWhatTheHandlerWrote(t *testing.T) {
	ops := newReplayOps(t)
	var final problemEntry
	for _, e := range ops.Catalogue() {
		if e.Class == "FINAL" && e.Status < 500 {
			final = e
			break
		}
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := ops.Write(r.Context(), "wrote-then-refused"); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		ops.Refuse(w, r, final)
	})
	mw := ops.Middleware(t, handler)
	req := httptest.NewRequest(http.MethodPost, "/probe", strings.NewReader("{}"))
	req.Header.Set("Idempotency-Key", "final-after-write")
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != final.Status {
		t.Fatalf("status = %d, want %d", rec.Code, final.Status)
	}
	if n := ops.Committed(t, "wrote-then-refused"); n != 0 {
		t.Fatalf("%d writes of a FINAL refusal were committed, want 0", n)
	}
	if rows := ops.KeyRows(t, "final-after-write"); rows != 1 {
		t.Fatalf("key rows = %d, want the stored refusal (1)", rows)
	}
}

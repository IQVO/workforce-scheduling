//go:build integration

package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// The stored answer keeps microseconds (timestamptz); a clock with nanoseconds must still see its own
// answer as the one the key kept. Linux clocks have nanoseconds, so a missing truncation turns every
// first request into a "lost race" there (the answer is rolled back and replayed).
func TestAFirstRequestIsNotTakenForALostRaceWhenTheClockHasNanoseconds(t *testing.T) {
	pool := pgtest.NewPool(t)
	uow, store := postgres.NewUnitOfWork(pool), postgres.NewIdempotencyStore(pool)
	calls := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
	})
	ns := time.Date(2026, 12, 20, 12, 0, 0, 123456789, time.UTC)
	mw := inboundhttp.KeyMiddleware(store, uow, func() time.Time { return ns })(next)
	req := httptest.NewRequest(http.MethodPost, "/probe", strings.NewReader("{}"))
	req.Header.Set("Idempotency-Key", "ns-clock")
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated || rec.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("first answer = %d replayed=%q", rec.Code, rec.Header().Get("Idempotency-Replayed"))
	}
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM idempotency_keys WHERE key = 'ns-clock'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("key rows = %d, %v", n, err)
	}
}

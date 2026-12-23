//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
)

// insertRow writes one outbox row directly and returns its id; tag names it in the assertions.
func insertRow(t *testing.T, pool *pgxpool.Pool, key, tag string) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(), `
		INSERT INTO outbox_events (event_id, topic, event_type, key, value) VALUES ($1, 'topic', $2, $3, $4) RETURNING id
	`, tag, "x.y."+tag, []byte(key), []byte(`{"tag":"`+tag+`"}`)).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// rowState is what a test reads back about one row.
type rowState struct {
	Published bool
	Attempts  int
	LastError string
}

func readRow(t *testing.T, pool *pgxpool.Pool, tag string) rowState {
	t.Helper()
	var s rowState
	var lastErr *string
	err := pool.QueryRow(context.Background(), `SELECT published_at IS NOT NULL, attempts, last_error FROM outbox_events WHERE event_id = $1`, tag).Scan(&s.Published, &s.Attempts, &lastErr)
	if err != nil {
		t.Fatalf("row %s: %v", tag, err)
	}
	if lastErr != nil {
		s.LastError = *lastErr
	}
	return s
}

// scriptedSink records what the relay sends, in order, and fails the sends fail says to.
type scriptedSink struct {
	mu   sync.Mutex
	sent []string
	// fail, when set, decides per tag whether the send fails.
	fail func(tag string) error
	// onSend, when set, runs before the send is recorded (a test blocks here).
	onSend func(tag string)
}

func (s *scriptedSink) Send(_ context.Context, m events.Message) error {
	if s.onSend != nil {
		s.onSend(m.EventID)
	}
	if s.fail != nil {
		if err := s.fail(m.EventID); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, m.EventID)
	return nil
}

func (s *scriptedSink) tags() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sent...)
}

var errBroker = errors.New("broker down")

// countingObserver counts what the relay reports.
type countingObserver struct{ published, failed, passes atomic.Int64 }

func (c *countingObserver) OutboxPublished(n int) { c.published.Add(int64(n)) }
func (c *countingObserver) OutboxFailed()         { c.failed.Add(1) }
func (c *countingObserver) OutboxRelayPass()      { c.passes.Add(1) }

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newRelay(pool *pgxpool.Pool, sink postgres.Sink, opts ...postgres.RelayOption) *postgres.OutboxRelay {
	return postgres.NewOutboxRelay(pool, sink, quietLogger(), append([]postgres.RelayOption{postgres.WithMaxAttempts(0)}, opts...)...)
}

// eventually polls cond until it holds or ten seconds pass, then fails with what.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	eventuallyWithin(t, what, 10*time.Second, cond)
}

// eventuallyWithin polls cond until it holds or the time is up, then fails with what.
func eventuallyWithin(t *testing.T, what string, within time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func tagN(prefix string, i int) string { return fmt.Sprintf("%s%d", prefix, i) }

// unpublished is how many outbox rows no relay has published yet.
func unpublished(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM outbox_events WHERE published_at IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// connect opens one plain connection on the database at dsn, closed when the test ends.
func connect(t *testing.T, dsn string) (*pgx.Conn, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.WithoutCancel(ctx)) })
	return conn, ctx
}

// recordedEvent is one message of the outbox, reduced to what the tests compare.
type recordedEvent struct {
	Name    string
	ShiftID string
	Version int64
}

// recordingSink is the real outbox writer plus a reader of the rows it wrote: the tests assert on
// what a unit of work left in outbox_events, decoded from the stored CloudEvent.
type recordingSink struct {
	*postgres.OutboxWriter
	pool *pgxpool.Pool
}

var _ ports.EventSink = (*recordingSink)(nil)

func newRecordingSink(_ *testing.T, pool *pgxpool.Pool) *recordingSink {
	return &recordingSink{OutboxWriter: postgres.NewOutboxWriter(pool, events.Encoder{}), pool: pool}
}

// messages returns every row of the outbox, in publication order.
func (s *recordingSink) messages(t *testing.T) []events.Message {
	t.Helper()
	rows, err := s.pool.Query(context.Background(), `SELECT event_id, topic, event_type, key, value, headers FROM outbox_events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []events.Message
	for rows.Next() {
		var m events.Message
		var headers []byte
		if err := rows.Scan(&m.EventID, &m.Topic, &m.EventType, &m.Key, &m.Value, &headers); err != nil {
			t.Fatal(err)
		}
		var hs []struct{ Key, Value string }
		if err := json.Unmarshal(headers, &hs); err != nil {
			t.Fatal(err)
		}
		for _, h := range hs {
			m.Headers = append(m.Headers, events.Header{Key: h.Key, Value: h.Value})
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (s *recordingSink) events(t *testing.T) []recordedEvent {
	t.Helper()
	var out []recordedEvent
	for _, m := range s.messages(t) {
		ev, err := cloudevents.Decode(m.Value)
		if err != nil {
			t.Fatalf("outbox row %s: %v", m.EventID, err)
		}
		var data struct {
			Version int64 `json:"version"`
		}
		if err := json.Unmarshal(ev.Data(), &data); err != nil {
			t.Fatal(err)
		}
		out = append(out, recordedEvent{Name: m.EventType[strings.LastIndex(m.EventType, ".")+1:], ShiftID: ev.Subject(), Version: data.Version})
	}
	return out
}

func (s *recordingSink) names(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, ev := range s.events(t) {
		out = append(out, ev.Name)
	}
	return out
}

// newLeakSafePool returns a pool on a fresh database. The pool is closed when the test passes and
// left alone when it fails: pgxpool.Close waits for every connection to come back, so a leaking
// unit of work (a transaction nobody ended) would turn a failed assertion into a hang until the
// test binary times out. The databases of a failed run die with the container.
func newLeakSafePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return newLeakSafePoolWith(t, func(_ *testing.T, dsn string) string { return dsn })
}

// newLeakSafePoolWith is newLeakSafePool on a DSN the caller adjusts, for a session setting say.
func newLeakSafePoolWith(t *testing.T, adjust func(*testing.T, string) string) *pgxpool.Pool {
	t.Helper()
	pool, err := postgres.NewPool(context.Background(), adjust(t, pgtest.URL(t)))
	if err != nil {
		t.Fatal(err)
	}
	if got := pool.Config().MaxConns; got != documentedMaxConns {
		t.Fatalf("the pool holds at most %d connections, ADR 0007 says %d", got, documentedMaxConns)
	}
	t.Cleanup(func() {
		if !t.Failed() {
			pool.Close()
		}
	})
	return pool
}

// documentedMaxConns is the pool size ADR 0007 states. The tests run writers in parallel and need
// it: a pool of one would turn every second connection into a wait.
const documentedMaxConns = 10

// shiftID is the n-th valid shift id of a test.
func shiftID(n int) shared.ScheduledShiftId {
	return shared.ScheduledShiftId(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5d-%012x", n))
}

// declareShift declares a one-off shift whose local date is the date of start (RFC 3339 text,
// carrying the offset the shift keeps).
func declareShift(t *testing.T, n int, site shared.SiteCode, code, start, end string) *calendar.ScheduledShift {
	t.Helper()
	w := calendar.Window{Start: mustTime(t, start), End: mustTime(t, end)}
	date, err := shared.ParseLocalDate(start[:10])
	if err != nil {
		t.Fatal(err)
	}
	s, err := calendar.DeclareShift(now, shiftID(n), site, date, shared.ShiftCode(code), w, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// watchedUnitOfWork wraps the real unit of work and, when a top-level unit returns (normally, with
// an error or by panic), checks that the transaction it opened has ended: a transaction left open
// holds its row locks and its pooled connection, and would otherwise show up only as a wedge of
// the tests that come after it. A leaked transaction is rolled back here so the pool stays usable.
type watchedUnitOfWork struct {
	t     *testing.T
	inner ports.UnitOfWork
}

func watched(t *testing.T, pool *pgxpool.Pool) watchedUnitOfWork {
	return watchedUnitOfWork{t: t, inner: postgres.NewUnitOfWork(pool)}
}

func (w watchedUnitOfWork) Do(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, nested := pgtx.From(ctx); nested {
		return w.inner.Do(ctx, fn)
	}
	var tx pgx.Tx
	defer func() { w.assertEnded(tx) }()
	return w.inner.Do(ctx, func(ctx context.Context) error {
		tx, _ = pgtx.From(ctx)
		return fn(ctx)
	})
}

// assertEnded fails the test when the transaction still answers: a finished one refuses every
// statement with pgx.ErrTxClosed.
func (w watchedUnitOfWork) assertEnded(tx pgx.Tx) {
	w.t.Helper()
	if tx == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := tx.Exec(ctx, `SELECT 1`); errors.Is(err, pgx.ErrTxClosed) {
		return
	}
	w.t.Errorf("the unit of work returned and left its transaction open")
	_ = tx.Rollback(ctx)
}

//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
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

// recordedEvent is one row of the table the recording sink writes.
type recordedEvent struct {
	Name    string
	ShiftID string
	Version int64
}

// recordingSink is a ports.EventSink that stores the events of a unit of work in a table of the
// same transaction, the way the outbox adapter of a later change will: the events commit or
// roll back with the rows. The table is created by the test, not by a migration.
type recordingSink struct{ pool *pgxpool.Pool }

var _ ports.EventSink = (*recordingSink)(nil)

func newRecordingSink(t *testing.T, pool *pgxpool.Pool) *recordingSink {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `CREATE TABLE recorded_events (seq BIGSERIAL PRIMARY KEY, name TEXT NOT NULL, shift_id TEXT NOT NULL, version BIGINT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	return &recordingSink{pool: pool}
}

func (s *recordingSink) Append(ctx context.Context, events ...calendar.Event) error {
	var q interface {
		Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	} = s.pool
	if tx, ok := pgtx.From(ctx); ok {
		q = tx
	}
	for _, e := range events {
		id, version := identify(e)
		if _, err := q.Exec(ctx, `INSERT INTO recorded_events (name, shift_id, version) VALUES ($1, $2, $3)`, e.EventName(), id, version); err != nil {
			return err
		}
	}
	return nil
}

func identify(e calendar.Event) (string, int64) {
	switch ev := e.(type) {
	case calendar.ShiftScheduled:
		return ev.ScheduledShiftId.String(), int64(ev.Version)
	case calendar.ShiftCancelled:
		return ev.ScheduledShiftId.String(), int64(ev.Version)
	}
	return "", 0
}

func (s *recordingSink) events(t *testing.T) []recordedEvent {
	t.Helper()
	rows, err := s.pool.Query(context.Background(), `SELECT name, shift_id, version FROM recorded_events ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []recordedEvent
	for rows.Next() {
		var ev recordedEvent
		if err := rows.Scan(&ev.Name, &ev.ShiftID, &ev.Version); err != nil {
			t.Fatal(err)
		}
		out = append(out, ev)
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

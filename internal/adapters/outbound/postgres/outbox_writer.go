package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres/pgtx"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// OutboxWriter is the pgx-backed ports.EventSink: it encodes each domain event as a CloudEvents
// message and inserts it into outbox_events on the transaction carried by ctx, so the message
// commits or rolls back with the aggregate write and the idempotency answer of the same unit of
// work. It never touches the broker: the relay publishes the rows afterwards.
//
// Encoding happens before the first insert, so an event that cannot be encoded fails the unit of
// work with nothing written. Called with no transaction in ctx, the inserts still run as one
// transaction of their own: a batch is written whole or not at all.
type OutboxWriter struct {
	pool *pgxpool.Pool
	enc  events.Encoder
}

// NewOutboxWriter returns a writer over pool that encodes with enc.
func NewOutboxWriter(pool *pgxpool.Pool, enc events.Encoder) *OutboxWriter {
	return &OutboxWriter{pool: pool, enc: enc}
}

// Append implements ports.EventSink.
func (w *OutboxWriter) Append(ctx context.Context, evs ...calendar.Event) error {
	if len(evs) == 0 {
		return nil
	}
	msgs, err := w.enc.EncodeAll(ctx, evs...)
	if err != nil {
		return fmt.Errorf("outbox: %w", err)
	}
	if tx, ok := pgtx.From(ctx); ok {
		return insertMessages(ctx, tx, msgs)
	}
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("outbox: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := insertMessages(ctx, tx, msgs); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("outbox: commit: %w", err)
	}
	return nil
}

// headerJSON is the stored shape of one Kafka header.
type headerJSON struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func marshalHeaders(hs []events.Header) ([]byte, error) {
	out := make([]headerJSON, len(hs))
	for i, h := range hs {
		out[i] = headerJSON{Key: h.Key, Value: h.Value}
	}
	return json.Marshal(out)
}

func unmarshalHeaders(raw []byte) ([]events.Header, error) {
	var in []headerJSON
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	out := make([]events.Header, len(in))
	for i, h := range in {
		out[i] = events.Header{Key: h.Key, Value: h.Value}
	}
	return out, nil
}

// insertMessages inserts the messages one statement each, in order, so their ids follow the order
// the events were raised in.
func insertMessages(ctx context.Context, q querier, msgs []events.Message) error {
	for _, m := range msgs {
		headers, err := marshalHeaders(m.Headers)
		if err != nil {
			return fmt.Errorf("outbox: headers of %s: %w", m.EventType, err)
		}
		if _, err := q.Exec(ctx, `
			INSERT INTO outbox_events (event_id, topic, event_type, key, value, headers)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, m.EventID, m.Topic, m.EventType, m.Key, m.Value, headers); err != nil {
			return fmt.Errorf("outbox: insert %s: %w", m.EventType, err)
		}
	}
	return nil
}

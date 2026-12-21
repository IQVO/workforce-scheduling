-- The transactional outbox. One row per CloudEvents message: the use case appends it in the SAME
-- transaction as the aggregate write, and the relay publishes it afterwards (ADR 0009). value is the
-- full structured-mode envelope, event_id the CloudEvents id minted once for the occurrence (a
-- redelivery carries the same id), key the Kafka message key (the scheduled shift id). headers is a
-- JSON list of {key, value} pairs: the content type and the W3C trace context captured when the
-- event was written.
--
-- id is the publication order: the relay claims the unpublished rows in id order. attempts counts
-- the sends of the row (a successful one included); a row that failed `OUTBOX_MAX_ATTEMPTS` times
-- is no longer claimed and keeps its last_error until an operator re-arms it.
CREATE TABLE outbox_events (
    id           BIGSERIAL PRIMARY KEY,
    event_id     TEXT        NOT NULL,
    topic        TEXT        NOT NULL,
    event_type   TEXT        NOT NULL,
    key          BYTEA       NOT NULL,
    value        BYTEA       NOT NULL,
    headers      JSONB       NOT NULL DEFAULT '[]',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at TIMESTAMPTZ,
    attempts     INTEGER     NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    last_error   TEXT
);

-- The relay only ever reads the unpublished tail: keep that scan tiny.
CREATE INDEX outbox_events_unpublished ON outbox_events (id) WHERE published_at IS NULL;

-- A row may only be claimed while no earlier unpublished row of the same key exists, so the relay probes the
-- unpublished rows of one key by (key, id).
CREATE INDEX outbox_events_unpublished_key ON outbox_events (key, id) WHERE published_at IS NULL;

-- The purge deletes published rows by age, oldest first.
CREATE INDEX outbox_events_published_at ON outbox_events (published_at, id) WHERE published_at IS NOT NULL;

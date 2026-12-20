-- The answers of requests made with an Idempotency-Key (the REST adapter's middleware). Only
-- answers that are final for the request are stored (2xx, and the 4xx refusals whose class says
-- so); a 5xx is never stored. The first writer of a key wins (the primary key plus ON CONFLICT);
-- an answer older than the 24 hour window is replaced by the next writer. fingerprint identifies
-- the request (method, path, body) so the same key with another request can be told apart.
CREATE TABLE idempotency_keys (
    key          TEXT COLLATE "C" PRIMARY KEY CHECK (length(key) BETWEEN 1 AND 128),
    fingerprint  TEXT        NOT NULL,
    status       INTEGER     NOT NULL CHECK (status >= 200 AND status < 500),
    content_type TEXT        NOT NULL DEFAULT '',
    body         BYTEA       NOT NULL DEFAULT ''::bytea,
    created_at   TIMESTAMPTZ NOT NULL
);

CREATE INDEX idempotency_keys_created_at ON idempotency_keys (created_at);

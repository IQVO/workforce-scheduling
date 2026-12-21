# ADR 0008: The REST surface and the API composition root

## Status

Accepted (2026-12-20).

## Context

ADR 0006 defines the use cases and ADR 0007 the Postgres adapter that carries them. The shift calendar now needs its
REST API (`apis/openapi.yaml`), a binary that boots on Postgres, and the fleet rules for retried requests and problem
documents. This decision records how the inbound adapter, the idempotency store and `cmd/api` are built. It adds no
MCP tool, no Kafka message and no outbox.

## Decision

1. **Resources.** Plural kebab-case nouns, one handler per use case, commands as collection-style `POST`s:
   `POST|GET /sites/{site}/shift-patterns`, `GET|PUT /sites/{site}/shift-patterns/{code}`,
   `POST .../{code}/retirements`, `POST .../{code}/schedulings` (a range), `POST|GET /sites/{site}/scheduled-shifts`,
   `GET /scheduled-shifts/{id}`, `POST /scheduled-shifts/{id}/reschedules` and `.../cancellations`, plus `/healthz`,
   `/readyz` and `/metrics`. A retirement, a reschedule and a cancellation answer `200` with the changed resource
   (they change an existing one, as a lift or a suspension does elsewhere in the fleet); a definition, a shift and a
   range answer `201`, the first two with a `Location`.
2. **One resource creates a shift, two shapes.** `POST /sites/{site}/scheduled-shifts` schedules a pattern's
   occurrence when the body names `pattern_code` and declares a one-off shift when it names `code`, `start` and
   `end`. Two sub-resources would split what the model calls one thing (a scheduled shift, ADR 0005) and give the
   same natural key two creation URLs; the shapes are told apart by one field and a body that mixes them or names
   neither is `422 invalid-shift-request`.
3. **Bodies.** The view types of the application layer, `snake_case` JSON, dates `YYYY-MM-DD`, instants RFC 3339
   with their offset, `scheduled_shift_id` for the shift id (ADR 0002). Two names follow the fleet guideline instead of
   the casing: a list answers `{items, nextCursor}` and pages with `limit` and `cursor`, because the guideline check
   (`.spectral/functions/restGuideline.js`, rule R7) requires exactly those. The pattern list is one view and is not
   paged. Request bodies reject unknown fields and trailing data. A body is at most 64 KiB (`413 payload-too-large`,
   by its declared length or by what is read, before the idempotency key is looked at) and a body must be
   `application/json`, with no charset or UTF-8 (`415 unsupported-media-type`); a request with no body takes no
   `Content-Type`. Every answer carries `X-Content-Type-Options: nosniff` and `Cache-Control: no-store`. Not done, and
   accepted: a JSON object that repeats a member name is read with the last one winning (detecting it needs a
   decoder of our own); the 400 that net/http gives an invalid percent-escape in the path is its plain-text answer,
   written before the router; a site code may hold Unicode format characters (the rule refuses control characters
   only); a cursor is a position, not bound to a site or a filter (a cursor of another listing only moves the keyset,
   it leaks nothing).
4. **Problems.** Every non-2xx is `application/problem+json` with `type =
   https://errors.workforce-scheduling.warehouse-systems.dev/<slug>`. The slug is stable per sentinel and the same
   slugs are for MCP later. 404 `not-found`; 409 `concurrent-update`, `shift-already-scheduled`,
   `pattern-already-defined`, `pattern-retired`, `shift-cancelled`, `shift-already-cancelled`, `shift-started`,
   `shift-ended`, `shift-date-changed`, `no-change`, `idempotency-key-reused`; 422 `invalid-shift-request`,
   `pattern-does-not-run`, `invalid-breaks`, `invalid-window`, `invalid-name`, `invalid-zone`, `invalid-weekdays`,
   `invalid-pattern`, `invalid-range`, `invalid-site-code`, `invalid-shift-code`, `invalid-scheduled-shift-id`,
   `invalid-reason-code`, `invalid-local-date`, `invalid-time-of-day`; 400 `malformed-request-body`,
   `unknown-query-parameter`, `invalid-query-parameter`, `invalid-path-parameter` (a malformed path identifier never
   reaches a use case), `invalid-list-query` (limit, status or cursor), `idempotency-key-required`,
   `idempotency-key-invalid`; 413 `payload-too-large`; 415 `unsupported-media-type`; 405 `method-not-allowed` with `Allow`; 503 `dependency-unavailable` (`/readyz`) and
   `temporarily-unavailable`. An unmapped error is `500 internal-error`; the cause is logged and never echoed.
5. **Transient database errors are mapped at the edge.** A SQLSTATE `40001` (serialization failure), `57014`
   (statement timeout), any of class `08` (connection exception), `57P01`, `57P02`, `57P03` (the server shutting down
   or not accepting connections) or `53300` (too many connections), or a network error (a connect error whose cause
   is a refused dial, a reset connection, a deadline) anywhere in the error chain is `503 temporarily-unavailable`
   with `Retry-After: 1`. The adapter reads the code through `SQLState()` and the network error through `net.Error`,
   without importing a driver; the repositories return the driver error unchanged. It is never stored under an
   idempotency key.
6. **Idempotency.** `Idempotency-Key` (1..128 printable ASCII) is required on every `POST` and on `PUT`
   (`idempotency-key-required`, `idempotency-key-invalid`). The fingerprint is method, escaped path, query and body.
   A replay is byte-identical and carries `Idempotency-Replayed: true` (the guideline bans the other spelling); the
   same key with another fingerprint is `409 idempotency-key-reused` (an accepted correction of the 422 first
   proposed: the fleet idempotency rule, the replay-class document and the REST guideline all say 409). Every catalogue entry declares a replay class
   (`docs/idempotency-replay-classes.md`): FINAL answers are stored for 24 hours and replayed, RETRYABLE ones
   (`not-found`, `concurrent-update`, `no-change`, `pattern-does-not-run`) release the key, and a 5xx is never stored.
   A natural key is held for ever and a cancelled shift stays cancelled, so those refusals are FINAL; a pattern is
   named by its caller, so `not-found` may pass later and is RETRYABLE. The handler, the lookup and the store of a
   success run in one unit of work, so the aggregate, its events and the key commit together; a FINAL refusal is
   stored in a unit of its own after the handler's work rolled back; before an unstored refusal is answered the key is
   read again, so an in-flight duplicate replays the original's answer. The store (`idempotency_keys`, migration
   0002) enforces the window on read and on write, and a loop in `cmd/api` purges what is older than the window plus a
   five minute grace: one bounded delete per batch (500 rows, oldest first, rows another transaction holds are
   skipped), at most 100 batches per pass, every `IDEMPOTENCY_PURGE_INTERVAL` (default `1h`), counted on
   `workforce_scheduling_idempotency_purged_rows_total`.
7. **Edge validation.** `site` is a canonical site code: 1..64 bytes of valid UTF-8, no control character, no
   surrounding whitespace. `shared.NewSiteCode` now enforces the same rule, so the edge and the domain cannot
   disagree. The rule applies to the DECODED value of every path parameter (`{site}`, `{code}`, `{id}`): the
   router hands a handler the raw segment when the request carries a raw path (lower-case hex, an escaped slash),
   so the adapter unescapes it first, and `Caf%c3%a9`, `Caf%C3%A9` and `Café` are one site, `a%2Fb` is the site
   `a/b`, and `a%0ab` is refused like `a%0Ab`. A row stored under an earlier, looser rule that the stricter site
   code refuses is not loadable (the restore fails for that row); there is none before the first release. A NUL in
   the path is `404`, in the query or a body `400`, before an idempotency key is recorded; a query that does not
   percent-decode is `400`; the query dates `from` and `to` are parsed at the edge, so a malformed date never reaches
   SQL.
8. **Readiness.** `/readyz` is the drain gate plus a Postgres ping cached for three seconds; `/healthz` never flips.
9. **The discard sink is temporary** (replaced by the outbox writer of [ADR 0009](./0009-cloudevents-events-and-outbox.md); the package is gone). `internal/adapters/outbound/discard` is the `EventSink` of this change because
   the outbox arrives in the next one. It drops the events a unit of work raised: until then no domain event is
   published and nothing consumes one. The composition root names it where it wires it; the outbox change replaces it
   and deletes the package.
10. **`cmd/api`.** `runWith(ctx, getenv, onListen)` loads the configuration, applies the embedded migrations, opens
    the pool, builds the router and serves. `DATABASE_URL` is required: a missing one is a boot error naming it,
    raised before the listener binds. `MIGRATIONS_DATABASE_URL` defaults to `DATABASE_URL`, `HTTP_ADDR` to `:8080`,
    `SHUTDOWN_DRAIN_DELAY` to `5s` (a duration from 0 to five minutes, anything else is a boot error), `LOG_LEVEL` to
    `info`, `IDEMPOTENCY_PURGE_INTERVAL` to `1h` (above 0, up to 24 hours), `OTEL_SERVICE_NAME` to
    `workforce-scheduling`; `OTEL_EXPORTER_OTLP_ENDPOINT`, `SERVICE_VERSION` and `ENVIRONMENT` feed the telemetry. On
    SIGTERM `/readyz` flips to 503, the process waits the drain delay, drains HTTP, stops the purge loop (waiting for a
    pass in flight) and closes the pool last. The server bounds what it reads: 5 s for the headers, 30 s for the whole
    request, 120 s of idle keep-alive, 64 KiB of header. Postgres is the only runtime: no in-memory mode, and `cmd/`
    never imports the twin.
11. **Observability.** Logs are JSON `slog` with `trace_id` and `span_id` of the active span; a request line holds the
    method, the route pattern, the status and the duration and never a body, a header or a query value. Server spans
    and the request-duration histogram come from the OpenTelemetry chi middleware (route pattern as the span name,
    `traceparent` propagated), exported over OTLP/gRPC without ever blocking the service; `/metrics` serves a private
    Prometheus registry.

## Consequences

- A route without a spec operation, or the reverse, fails `TestRoutesAndSpecAgree`; every problem slug must appear
  in the spec text; a catalogue entry without a replay class fails its test.
- The first `apis/openapi.yaml` is new in its pull request, so the spec-breaking gate has nothing to compare.
- The replay-class template runs against the real middleware on a real Postgres.
- Events are not published until the outbox change; a consumer cannot depend on them yet.
- Every side effect of a handler must live inside its unit of work: a direct publish, a counter incremented in the
  handler or a call to another service outside it would run once per concurrent duplicate, because the copies of a
  request that lose the idempotency race run their handler in a transaction of their own and are rolled back. The
  state is never doubled today because the aggregate, its events and the key row are one transaction; a side effect
  that is not a row of that transaction is not covered by that guarantee.
- A handler that panics with `http.ErrAbortHandler` aborts the connection (the panic is re-raised after the recovery
  middleware); any other panic is a `500 internal-error` that does not echo it.
- Tests: the routes, the statuses a test saw the router answer and the spec must agree
  (`TestEveryStatusTheRouterAnsweredIsDeclaredForItsOperation`); the request span, its name and the inbound trace id
  are pinned with an in-memory exporter; `/healthz` is neither traced nor logged.

## Related

- [ADR 0002](./0002-scheduled-shift-key.md), [ADR 0005](./0005-shift-calendar-model.md),
  [ADR 0006](./0006-application-layer-and-ports.md), [ADR 0007](./0007-postgres-persistence.md).

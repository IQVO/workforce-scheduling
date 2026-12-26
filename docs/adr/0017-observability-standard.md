# ADR 0017: Observability standard v2

## Status

Accepted (2026-12-25).

## Context

Both binaries already set up OpenTelemetry. The fleet's standard v2 asks for more: every dependency and message traced,
logs correlated, business counters. Associate ids are personal data here, so telemetry must not carry them.

## Decision

- HTTP: request id, span, duration, request log, recover, on api and mcp. `/healthz` and `/readyz` are left out. The
  span target is the route pattern, never the raw path.
- Postgres: otelpgx on the pool, with pool stats. Error texts are replaced by class and SQLSTATE; parameters are never
  recorded.
- Kafka: one producer span per published message (outbox rows and dead letters). The outbox keeps storing the trace
  context at write time.
- MCP: a span per tool call, also for calls the SDK refuses, without the caller's text.
- Counters `workforce_scheduling.associate.assigned` and `workforce_scheduling.schedule.published`, by outcome and
  reason, behind `ports.ScheduleObserver`. The Prometheus `/metrics` series stay as they are.
- Logs and spans describe a database error by its SQLSTATE and a decode error by field and kind. The relay no longer
  logs the message key.

## Consequences

- A command counted as succeeded whose surrounding transaction then fails to commit is still counted.
- `x-dlq-error` keeps the cause of a store rejection; the log and the span do not.
- The service has no chart yet: `OTEL_*`, `SERVICE_VERSION` and `ENVIRONMENT` must be rendered for both components when
  one is written.

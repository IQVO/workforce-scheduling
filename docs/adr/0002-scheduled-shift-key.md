# ADR 0002: The scheduled shift key

## Status

Accepted (2026-12-19) as to the decision; the shape below is the proposal to be confirmed before any consumer
changes. Decision D9=b of the plan: introduce a new fleet-wide shift key (the plan's own recommendation was to
keep the free string; the owner chose the key).

## Context

`shiftId` is a free string in warehouse-planning, workforce-management, wes-work-planning, warehouse-ops-agent
and the e2e simulation, and in the console contracts. Nothing says which day or site a given string means, so a
reused string (`S1`) is ambiguous across days, and no context owns a shift's start and end.

Blast radius measured on origin/develop on 2026-12-19 (non-test files that mention a shift id):
workforce-management 31, warehouse-planning 22, warehouse-ops-agent 20, e2e-tests 4, wes-work-planning 3, and the
warehouse-console contracts for warehouse-ops-agent and warehouse-planning.

## Decision

- workforce-scheduling mints `scheduled_shift_id` when a `ScheduledShift` is created: a UUIDv7 string, opaque and
  immutable. The natural key (site, local date, shift pattern id) is unique beside it.
- `ScheduledShift` carries the shift window: `shift_start` and `shift_end` as RFC 3339 with offset, plus the
  planned breaks.
- The key reaches other contexts only through `ShiftScheduled` and `ShiftCancelled` events. Consumers keep a
  local, version-guarded copy keyed by `scheduled_shift_id` and by the natural key.
- Migration is additive. Every contract that carries `shift_id` gains an optional `scheduled_shift_id` beside
  it. Producers fill both while the legacy value is accepted; consumers prefer the new key and fall back to
  the legacy string joined through the natural key. Retiring `shift_id` is a separate ADR per repo after a
  caller grep across every repo's origin/develop.
- No context other than workforce-scheduling ever mints a `scheduled_shift_id`.

## Consequences

- Five or six repos are touched, one PR each, in the plan's Wave 2. Cost accepted by the owner.
- Risk: a producer that fills only one of the two fields. Mitigation: contract tests pin both fields during
  the window.
- warehouse-planning can replace its event-time window assumption (its ADR 0001) with the real window.

# ADR 0012: The work rule policy of a site, and how it narrows the shift calendar

## Status

Accepted (2026-12-23).

Amended by ADR 0023: the policy gains one optional value, `regular_shift_minutes`.

## Context

The shift calendar (ADR 0005) accepts any shift of at most 16 hours. A site has rules that are stricter than that
and that the scheduler of the next contexts will need to read: the longest shift, the shortest rest between two
shifts, the most minutes in a week, the most days in a row, and how many days ahead a schedule is published. This ADR
adds them as one aggregate, the **work rule policy**, with its application layer, Postgres table, REST resources and
event, and makes the one value the calendar can judge today, the longest shift, narrow what the calendar accepts. It
builds on ADR 0005 (the calendar), 0006 (application layer), 0007 (persistence), 0008 (REST), 0009 (events and the
outbox) and 0011 (the profile slice it follows) and changes none of their rules.

## Decision

### The aggregate

1. **One policy per site, identified by the site code.** The five values are always set together:

   | Field | Range (minutes or days) |
   | --- | --- |
   | `max_shift_minutes` | 60 to 960 |
   | `min_rest_minutes` | 0 to 2880 |
   | `max_weekly_minutes` | 60 to 10080, and not below `max_shift_minutes` |
   | `max_consecutive_days` | 1 to 31 |
   | `publish_notice_days` | 0 to 60 |

   Validation reports every broken field at once (`Violations`, each matching its own sentinel, all matching
   `ErrInvalidRules`), so one answer tells a client everything to fix.
2. **Define, then change.** `Define` makes version 1; `Change` replaces the five values, bumps the version and
   raises the event; values equal to the stored ones are `ErrNoChange` and raise nothing. A policy is replaced, never
   removed: there is no delete. The domain reads no clock and makes no id; the use case passes the instant. A clock
   that is behind the last change is clamped to it, so a stored policy never fails to restore after clock skew.
3. **The ceiling is shared with the calendar.** `max_shift_minutes` is at most 960, the 16 hour ceiling of the
   calendar, so a policy can only narrow what the calendar accepts. A test pins the two constants together, so
   raising one without the other fails.

### How the policy narrows the calendar

4. **The limit is judged where a shift gets a window**: creating a shift from a pattern, declaring a one-off shift,
   scheduling a range, and rescheduling a shift. A window longer than `max_shift_minutes` is `422
   shift-exceeds-site-maximum` and the detail names the length and the limit. A window exactly as long as the limit is
   accepted. The length is the real elapsed time of the window, so a night shift across a daylight-saving change is
   judged by its actual minutes.
5. **A range is judged whole**: one day over the limit refuses the range and leaves nothing behind, as every other
   refusal of a range does (ADR 0008).
6. **Nothing is judged retroactively.** A tighter policy never touches a shift already scheduled, and defining or
   redefining a *pattern* is not judged: the policy may change after the pattern, and the check bites when a shift is
   scheduled. A site without a policy is limited by the calendar's ceiling alone.
7. **The policy is read with a plain read inside the unit of work, with no lock.** A policy changed by another request
   a moment later is judged by the next command; a shift is not held back by a lock on the policy. The cost is a shift
   created at the instant a limit tightens, which the limit then does not touch (point 6 already accepts this).

### Postgres

8. **One table, migration `0005_work_rule_policies`.** `site` is `TEXT COLLATE "C"` (byte order, as in ADR 0011),
   instants are `timestamptz`, `version` guards every `UPDATE`. The CHECK constraints repeat the ranges, the weekly
   cap holding the longest shift, `version >= 1` and `updated_at >= defined_at`; they are a backstop for a writer that
   is not this service. A row that breaks an invariant the CHECKs do not cover (a site with surrounding blanks or a
   control character) restores as `ErrInvalidSnapshot` naming the site.
9. **`Save(ctx, policy, expected)`** inserts when `expected` is 0 with `ON CONFLICT (site) DO NOTHING`, and a stored
   site is `ErrPolicyExists` by the rows the insert affected (a unique violation would abort the transaction, which
   the REST edge's idempotency unit owns); otherwise it updates `WHERE site = $1 AND version = $expected`, with no row
   affected as `ErrConcurrentUpdate`. A request is a full replacement, so a first definition that loses the race to
   another one is not refused: `SetWorkRules` runs its unit once more, in the same transaction, which now finds the
   winner's row under `GetForUpdate` and applies as a change. Of several first definitions racing, one is `201`; each
   of the others is `200` (a change over the winner's values, one event each) or `409 no-change` when its values
   equal the ones it ran after. Only a request that loses the second attempt as well answers `409 concurrent-update`
   (RETRYABLE), which the row lock of the second unit makes close to impossible.
10. **`GetForUpdate` locks the row** and `Get` reads it with no lock. The repository contract runs against the twin and
    Postgres, in the default session and in a Tokyo session.

### REST

11. **Resources.** `PUT /sites/{site}/work-rules` defines (201 with `Location`) or replaces (200) and needs an
    `Idempotency-Key`; `GET /sites/{site}/work-rules` reads; `GET /work-rules` lists keyset paged by site in byte order
    (`limit` 1 to 500, default 100, `cursor`). The body always carries all five values: a missing one is refused, not
    read as 0.
12. **Status classes and replay classes.**

    | Answer | Slug | Replay class |
    | --- | --- | --- |
    | 404 | `work-rules-not-found` | RETRYABLE: a later request may define it |
    | 409 | `no-change` | RETRYABLE: another request may move the policy |
    | 409 | `concurrent-update` | RETRYABLE (existing): a change that lost the version guard, or a first definition that lost the race twice |
    | 422 | `invalid-work-rules` | FINAL: a function of the request alone |
    | 422 | `shift-exceeds-site-maximum` | RETRYABLE: a later request may loosen the limit or shorten the window |

    The edge rules are the calendar's: JSON only, at most 64 KiB, unknown fields and trailing data refused, a site taken
    as written (surrounding blanks refused, not trimmed).

### Event

13. **One type for the first definition and for every change**: `com.warehouse.wms.workforce-scheduling.workrulepolicy.WorkRulePolicyChanged`,
    `dataschema` `urn:warehouse:workforce-scheduling:events:WorkRulePolicyChanged:v1`, on the integration topic. The
    Kafka key and the `subject` are the site. The payload is `site`, the five values, `version` and `occurred_at`: the
    full state, so a consumer needs no other read.
    The entity segment is one word with no separators, as the fleet event standard asks. It was `work-rule-policy` until
    2026-12-24, before the first release and before any consumer, so the type changed in place and not to a `.v2`.
14. **What a consumer does.** Dedupe on `id`; keep the highest `version` per site. Order by `version`, never by
    `occurred_at`: a clock behind the previous change is raised to it (point 2), so `occurred_at` never goes back but
    two versions can share one, and it is equal to the CloudEvents `time`. A site that has never been
    announced has no policy: the calendar's ceiling applies, not a default value. The message is in
    `apis/asyncapi.yaml` with `x-no-consumer-reason`: the scheduler that will read the rest of the values has no handler
    yet.
15. **Order per key** holds for the reason ADR 0009 states: the versioned `UPDATE` locks the row before the use case
    appends the event. A refused, unchanged or replayed request raises nothing.

### Wiring and tests

16. **`cmd/api` composes `RulesService` over the Postgres repository and the outbox writer**, and the shift service
    reads the policy through the same repository. No new environment variable.
17. **Tests.** The domain package has 100% coverage and a mutation run with no survivor; use case and property tests
    check the service against a model; HTTP tests cover every route, slug, edge rule and the drift of spec, catalogue
    and replay classes; the Postgres suite covers the constraints, the lock and the first-definition race; a flow on
    real Postgres and Kafka reads the topic back for exactly one event per effective command; godog scenarios are in
    `features/work_rules.feature`.

## Consequences

- The longest shift of a site is enforced where the calendar creates a shift; the other four values are stored,
  published and served, and nothing enforces them yet. The contexts that need them read the event or the resource; they
  are not enforced by this service until a scheduler exists.
- The OpenAPI and AsyncAPI changes are additive only (checked against the previous base with the spec-breaking kit).
- A tighter policy leaves shifts that break it in the calendar. A report of such shifts is a new read model, not
  a field added here.
- Versions in the events are consecutive per site, because every effective change raises one.
- There is no way to remove a policy. A site that must go back to the calendar's ceiling sets 960.

## Related

- [ADR 0005](./0005-shift-calendar-model.md): the calendar and its 16 hour ceiling.
- [ADR 0007](./0007-postgres-persistence.md): the schema conventions, the unit of work, the keyset and the collation lesson.
- [ADR 0008](./0008-rest-surface.md): the resources, the problem catalogue, idempotency and the edge rules reused here.
- [ADR 0009](./0009-cloudevents-events-and-outbox.md): the envelope, the outbox, the relay and the order per key.
- [ADR 0011](./0011-work-profile-persistence-rest-and-events.md): the slice this one follows.

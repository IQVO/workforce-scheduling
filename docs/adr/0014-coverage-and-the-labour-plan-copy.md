# ADR 0014: Coverage and the labour plan copy: the heads a plan requires against the heads a roster publishes

## Status

Accepted (2026-12-24).

## Context

The work schedule (ADR 0013) says who works which shift. Nothing says whether that is enough. warehouse-planning decides
how many heads each process path needs for one shift and announces it as `LabourPlanCommitted`; this service is the first
consumer of that event. It keeps the plan in a local copy and sets it against the roster, per scheduled shift and path, so
a planner sees a shortfall and downstream services hear of it. This ADR builds on 0003 (consumed contracts are local
copies), 0009 (events and the outbox) and 0013 (the roster) and changes none of their rules.

No REST or MCP call goes to warehouse-planning: its facts arrive as events and nothing else.

## Decision

### What is consumed

1. **One type of one topic.** Topic `warehouse.warehouse-planning.events`, type
   `com.warehouse.wes.warehouse-planning.labourplan.LabourPlanCommitted`, dataschema
   `urn:warehouse:warehouse-planning:events:LabourPlanCommitted:v1`. Every other type of the topic (the drift event, the
   capacity and forecast events) is ignored: counted as `unknown`, committed past, never an error.
2. **The producer's key is the contract.** The Kafka key and the CloudEvents `subject` are `<site_id>/<shift_id>/<path_id>`;
   the consumer refuses a message whose key or subject is not that, whatever the data says.
3. **The contract is pinned, not remembered.** The producer's `apis/asyncapi.yaml` is copied byte for byte to
   `internal/adapters/inbound/kafka/testdata/warehouse-planning.asyncapi.yaml` and registered in `contracts/pinned.json`; the
   `pinned-contracts` job fails when it drifts from the producer's `develop`. The contract test reads the producer's own
   examples from the pin and drives them through the real decoder, so a producer change that breaks this reader fails here.
4. **The consumed event is not declared in this service's AsyncAPI as a channel.** `TestAsyncAPIListsExactlyTheEventsTheDomainRaises`
   pins the file to the one topic this service writes; the consumed message is described in the prose of the
   `info.description` and here instead.

### The copy

5. **`labour_plan_requirements`** (migration 0008) holds one row per `(site, shift_id, path_id)` as the producer keys it:
   the heads, the hours, the optional shift start, the source of the heads (`request`, `forecast`), the version and when it
   arrived. Every text key is `COLLATE "C"`. Every CHECK is refused at raw SQL by a test.
6. **The version guard lives in the store.** A row is replaced only by a strictly higher version: the upsert's `WHERE` clause
   makes an equal or older write a no-op even when two writers race past the caller's own check. Equal, lower, a redelivery
   and many in a row out of order all keep the highest.
7. **The claim is one unit of work with the apply.** No claim table existed for consumers, so `consumed_events(consumer,
   event_id)` was added. The claim of the CloudEvents id, the save of the plan, the recompute of the coverage and the
   events it raises commit together or not at all: a failed apply leaves nothing and the redelivery applies once. A claim
   made by an earlier committed transaction makes a redelivery a no-op.
8. **A store refusal is told from an outage.** An error of SQLSTATE class 22 (data exception) or 23 (integrity) is the data's:
   it wraps `ports.ErrStoreRejected` and the message is dead-lettered. Everything else (a lost connection, a timeout, a
   failover, a serialization failure) is the environment's and is retried.
9. **A plan that names no scheduled shift is kept and unmatched.** `scheduled_shift_id` is optional in the producer's
   contract (a legacy plan carries only the planner's own `shift_id`). Such a plan is stored, counted
   (`workforce_scheduling_labour_plan_messages_total{outcome="unmatched"}`) and listed (`GET /coverage/unmatched`), and feeds
   no coverage row. Matching it by `(site, shift_id, local date of shift_start)` is a follow-up, **not built**: the shift
   key is not yet adopted fleet-wide and a guess would put heads on the wrong shift.

### The coverage

10. **`coverage`** has one row per `(scheduled_shift_id, path_id)`: `site`, `required_heads`, `required_version` (the plan
    version the heads came from, 0 while no plan names the key), `published_heads`, `draft_heads`, `gap_heads`,
    `site_mismatch`, `last_gap_announced` (the gap of the last event raised, NULL while none), `version` and `updated_at`.
    A CHECK ties `gap_heads` to `max(0, required_heads - published_heads)`.
11. **Only a published roster closes a gap.** `published_heads` counts the assignments of PUBLISHED schedules to that shift
    whose intended path is the path; `draft_heads` counts the same for DRAFT schedules and is shown for the planner. A
    draft never counts toward the gap and never raises anything, consistent with ADR 0013's "a draft is silent".
12. **A row exists as soon as a plan or a roster names its key.** A plan for a shift this database does not hold still gets
    its row (the requirement arrived first, the shift copy may follow): there is no foreign key to the calendar. An
    assignment to a path no plan names makes a row with `required_heads` 0.
13. **A plan of another site than the shift is kept, flagged `site_mismatch` and never announced.** The shift decides which
    site a roster belongs to; a plan that names another is a data problem somebody has to look at, not a gap.
14. **The recompute is one statement per refresh**, in the unit of work of its cause: the consumer applying a newer plan,
    the publication of a schedule, an assignment or an unassignment in a published schedule, and an assignment or an
    unassignment in a draft (for `draft_heads`). It creates the missing rows, takes the row locks in the byte order of the
    keys (so two writers never wait in a circle), then recounts from the assignment table and rewrites only the rows
    whose facts differ, moving `version` by one. A refresh runs once per unit of work. The count reads the assignment
    table through the index `(scheduled_shift_id, intended_path)`, which replaces the index on the shift alone.
15. **Lock footprint.** One refresh locks one coverage row per affected `(shift, path)`; a publication of a roster refreshes
    every shift and path it touches in one statement, in key order. The plan copy is serialised per plan key by one
    transaction-scoped advisory lock (a row lock cannot hold a row that is not stored yet).
16. **The schedule aggregate and its events are untouched.** The coverage is a projection beside it: the schedule use cases
    call a `CoverageProjector` port, with a twin in memory that the same contract suite covers.

### The event

17. **`CoverageGapDetected`** (`com.warehouse.wms.workforce-scheduling.coverage.CoverageGapDetected`, topic
    `warehouse.workforce-scheduling.events`, key and subject `<site>/<scheduled_shift_id>/<path_id>`, dataschema
    `urn:warehouse:workforce-scheduling:events:CoverageGapDetected:v1`) is raised only when the gap after a recompute differs
    from `last_gap_announced`, as warehouse-planning's `LabourPlanDriftDetected` is raised only when the drift changes. The
    first computation of a row with no gap raises nothing; a gap that opens, changes, closes (payload `gap_heads: 0`) and
    reopens is announced each time, and never twice for one value.
18. **`version` is the version of the coverage row**, strictly increasing per key and **not consecutive**: the row moves
    on every change of what it says (a draft, a change of the plan) and the event is raised only when the gap moves.
    Consumers keep the highest `version` per `(scheduled_shift_id, path_id)` and dedupe on the CloudEvents `id`.
19. **Additive.** The message and its schemas are added to the AsyncAPI; `asyncapi_breaking.py` reports no breaking change.
    `x-no-consumer-reason` is set: no consumer declares the type yet.

### The consumer

20. **Own group, off unless set.** `LABOUR_PLAN_CONSUMER_GROUP` names the consumer group; unset or blank means the consumer
    is not started and the service runs as before. The group is stable (it resumes from its committed offset: the copy is in
    Postgres, not in memory) and a new group reads from the earliest offset. It joins only after the topic exists.
21. **Policy.** A message that is not a CloudEvent, that breaks the published contract (the dataschema, a missing or negative
    value, a key that is not site/shift/path) or that the store refuses goes to `warehouse.warehouse-planning.events.dlq`
    (written with every in-sync replica acknowledging, with the source topic, partition, offset, the reason and the time)
    and its offset is committed past. A failure that is the environment's is retried with a backoff from 500 ms to 30 s and
    never dead-lettered, its offset stays uncommitted. **A failure nobody classified holds the partition**, retried and
    logged, until it is fixed or the consumer is stopped: parking it would lose a plan silently. A shutdown that interrupts
    a message leaves it uncommitted and never dead-letters it.
22. **Observable.** `workforce_scheduling_labour_plan_messages_total{outcome}` (applied, unmatched, duplicate, stale, unknown,
    poison, retried, other) and `workforce_scheduling_labour_plan_last_applied_timestamp_seconds`; a span per message
    continuing the producer's trace. Log lines carry no line break an event put there.

### The reads

23. `GET /coverage` (filters `site`, `scheduled_shift_id`, `path_id`, `gap=open|closed`; `limit` 1 to 500, default 100;
    `cursor`, keyset on the bytes of `(site, scheduled_shift_id, path_id)`), `GET /coverage/{scheduled_shift_id}/{path_id}`
    (404 `coverage-not-found`, RETRYABLE) and `GET /coverage/unmatched` (the legacy plans with the count of all of them).
    Reads only; additive for `oasdiff`.

## Consequences

- A plan that arrives before its shift, or for a site the shift is not of, is visible and never lost.
- Until the shift key is adopted fleet-wide, every legacy plan is unmatched: its heads are listed, and no gap is announced
  for it. `docs/before-first-release.md` carries this.
- `warehouse.workforce-scheduling.events` must exist before any release: the event is written there by the relay, and
  the topic is created by the platform, not by this service.
- A recompute holds row locks only for the keys it refreshes; the longest is the publication of a roster.
- Rejected and not done: a coverage per draft schedule (a draft is private), a foreign key to the calendar (the plan may
  precede the shift), matching a legacy plan by its date (a guess), and a REST call to warehouse-planning (ADR 0003).

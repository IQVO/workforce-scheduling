# ADR 0009: CloudEvents 1.0 as the event envelope, the transactional outbox and the Kafka relay

## Status

Accepted (2026-12-21). It replaces the temporary discard sink of ADR 0008 (decision 9) and moves the two shift events
of the catalogue of ADR 0003 from planned to built.

## Context

ADR 0006 gave the use cases an `EventSink` port and left the adapter to a later change; ADR 0008 wired a sink that
drops every event. A command already raises the facts the other contexts need (a shift was scheduled, it changed, it
was cancelled), so this change publishes them. The fleet rules apply: CloudEvents 1.0 in structured mode on every
Kafka message, events only through a transactional outbox, at-least-once delivery with consumers that dedupe on the
event id, and no write to Kafka from a handler.

## Decision

### Events and topic

1. **Fourteen types, one topic.** `ShiftScheduled` and `ShiftCancelled` (entity `shift`), since ADR 0011
   `QualificationGranted` and `QualificationRevoked` (entity `associate`), since ADR 0012 `WorkRulePolicyChanged`
   (entity `workrulepolicy`), since ADR 0013 `SchedulePublished`, `AssociateScheduled` and `AssociateUnscheduled`
   (entity `schedule`) since ADR 0014 `CoverageGapDetected` and since ADR 0023 `CoverageEvaluated` (entity `coverage`) and since ADR 0016 `ScheduleAdherenceMissed` (entity `adherence`) and since ADR 0018 `TimeOffApproved` (entity `timeoff`) and since ADR 0019 `FlexOfferOpened`, `FlexOfferAccepted` and `FlexOfferClosed` (entity `flexoffer`), go to `warehouse.workforce-scheduling.events`. The type is `com.warehouse.wms.workforce-scheduling.<entity>.<EventName>`:

   | Type | Raised when |
   |---|---|
   | `com.warehouse.wms.workforce-scheduling.shift.ShiftScheduled` | a shift is scheduled, and again after every change to its window or breaks |
   | `com.warehouse.wms.workforce-scheduling.shift.ShiftCancelled` | a shift is cancelled |
   | `com.warehouse.wms.workforce-scheduling.associate.QualificationGranted` | a qualification is granted to an associate, and again when its window is renewed (ADR 0011) |
   | `com.warehouse.wms.workforce-scheduling.associate.QualificationRevoked` | a qualification is taken away from an associate (ADR 0011) |
   | `com.warehouse.wms.workforce-scheduling.workrulepolicy.WorkRulePolicyChanged` | the work rules of a site are defined, and again after every change (ADR 0012) |
   | `com.warehouse.wms.workforce-scheduling.schedule.SchedulePublished` | a work schedule is published (ADR 0013) |
   | `com.warehouse.wms.workforce-scheduling.schedule.AssociateScheduled` | an associate is scheduled on a shift: for every assignment of a publication and for every assignment added after it (ADR 0013) |
   | `com.warehouse.wms.workforce-scheduling.schedule.AssociateUnscheduled` | an assignment of a published schedule is removed (ADR 0013) |
   | `com.warehouse.wms.workforce-scheduling.coverage.CoverageGapDetected` | the gap between the heads a plan requires and the heads of the published roster changes, and when it falls back to 0 (ADR 0014) |
   | `com.warehouse.wms.workforce-scheduling.coverage.CoverageEvaluated` | the heads a plan requires or the heads of the published roster scheduled on its path change, and for the first computation of a key, a fully covered one included (ADR 0023) |
   | `com.warehouse.wms.workforce-scheduling.adherence.ScheduleAdherenceMissed` | an assignment of a published schedule enters late or no show (ADR 0016) |
   | `com.warehouse.wms.workforce-scheduling.timeoff.TimeOffApproved` | a time off request is approved (ADR 0018) |
   | `com.warehouse.wms.workforce-scheduling.flexoffer.FlexOfferOpened` | a flex offer (VET or VTO) is opened over the gap or the surplus of the coverage (ADR 0019) |
   | `com.warehouse.wms.workforce-scheduling.flexoffer.FlexOfferAccepted` | an associate takes one head of a flex offer (ADR 0019) |
   | `com.warehouse.wms.workforce-scheduling.flexoffer.FlexOfferClosed` | a flex offer ends: filled, or closed with a reason code (ADR 0019) |

   The two `associate` types belong to the work profile (ADR 0010) and travel through this same outbox, topic and
   envelope; their payload and their consumer obligations are written in ADR 0011. Everything below that says
   "shift" holds for the shift events; the key and the subject of a qualification event are the associate id.
   `WorkRulePolicyChanged` belongs to the work rule policy of a site (ADR 0012), travels the same way and is keyed by
   the site code. The three `schedule` types belong to the roster (ADR 0013), travel the same way and are keyed, and
   subjected, by the schedule key `<site>/<from>/<to>` for `SchedulePublished` and by that key and the associate,
   `<site>/<from>/<to>/<associate_id>`, for the two assignment events: the relay sends one row of a key per pass, so a
   roster of thousands of assignments must not share one key.

2. **No analytics twin.** ADR 0003 lists the shift events as integration events only; the analytics topic is for the
   time-off facts that nobody else needs. The calendar publishes nothing on `warehouse.workforce-scheduling.analytics`.
3. **A reschedule is visible without a third event.** The domain raises `ShiftScheduled` again after a reschedule with
   the full current state and the next `version`; a consumer keeps the highest `version` per `scheduled_shift_id`. No
   `ShiftRescheduled` type exists and none is added. A pattern raises no event.
4. **Payload (`data`).** `snake_case`: `scheduled_shift_id` (ADR 0002), `site`, `shift_date` (the site's local date,
   `YYYY-MM-DD`), `shift_code`, `starts_at` and `ends_at` (RFC 3339 with the offset the shift stores, not converted
   to UTC), `breaks` (`offset_minutes`, `minutes`, `paid`; an empty list when there is none), `pattern_version` and
   `version` for a schedule; `scheduled_shift_id`, `site`, `shift_date`, `shift_code`, `reason_code` (a code, never
   free text) and `version` for a cancel. No person data: the calendar knows none. The `time` attribute is the instant
   the domain event occurred.
5. **One message per event; key and subject are the shift id.** The Kafka key and the CloudEvents `subject` are the
   `scheduled_shift_id`, hashed by kafka-go's hash balancer, so the events of one shift stay ordered on one partition.

### Envelope

6. **Only through the generated helper.** `internal/adapters/kafka/cloudevents` is generated from the fleet template;
   `internal/adapters/outbound/events` builds every message through it. `id` is a UUID version 4 minted once when the
   event is encoded and stored with the outbox row, so a relay retry republishes the same id. `dataschema` is
   `urn:warehouse:workforce-scheduling:events:<EventName>:v1`. A breaking payload change is a new `.v2` type with its
   own dataschema, never a change to a version 1 shape.
7. **Headers.** Every message carries `content-type: application/cloudevents+json; charset=UTF-8`, and the W3C
   `traceparent` (and `tracestate`) of the request that raised the event, read from the context when the event is
   written, so a consumer's span parents onto the request and not onto the relay.

### The outbox

8. **Same transaction as the write.** `postgres.OutboxWriter` implements `ports.EventSink`. It encodes every event
   first, then inserts into `outbox_events` on the transaction carried by the context, so the rows commit or roll back
   with the aggregate and with the idempotency answer of the same unit of work. A request that loses an idempotency
   race is rolled back whole, outbox rows included, so nothing is published outside the unit. An event that cannot be
   encoded (an event type without an encoder, an empty subject) fails the unit of work with nothing written: the
   failure is loud, never a skipped message. Called with no transaction, a batch of events is written in one
   transaction of its own.
9. **Table (migration 0003).** `outbox_events`: `id` (bigserial: the publication order), `event_id`, `topic`,
   `event_type`, `key`, `value` (the full structured-mode envelope), `headers` (jsonb list of key and value),
   `created_at`, `published_at` (null while unpublished), `attempts`, `last_error`. Partial indexes cover the
   unpublished rows by id, the unpublished rows by (key, id) and the published rows by age. The table name is the
   fleet's (`outbox_events`), as is the cap and re-arm convention below.
10. **The twin.** The in-memory store encodes the same way and keeps the messages; the repository contract
    (`internal/testing/repocontract`) gained the outbox cases (a keyed CloudEvent, ids per occurrence, an encode
    failure fails the unit, a rollback and a panic leave no message, order, an atomic batch) and runs on the twin and on
    Postgres.

### The relay

11. **A loop in `cmd/api`.** `postgres.OutboxRelay` claims at most `OUTBOX_BATCH_SIZE` unpublished rows in id order
    with `FOR UPDATE SKIP LOCKED` and publishes each to Kafka. Two instances claim disjoint rows.
12. **Order per key across instances.** A row is claimable only while no earlier unpublished row of the same key
    exists (and that earlier row has not reached the attempt cap). Plain `SKIP LOCKED` would let a second instance
    publish a shift's second event while the first instance still holds, or is retrying, the first. A pass publishes
    at most one row per key, which costs nothing for the calendar: a shift raises few events and a range of shifts
    uses one key each.

    Two preconditions make this correct, and both are the design's, not the database's. (1) **Id order equals
    commit order per key** only because every writer of a shift locks the aggregate row (the versioned `UPDATE` of
    `Save`) before it appends an event, so two writers of one shift are serialised before their outbox inserts. A
    future writer that appends an event for a shift without locking the aggregate would break the gate's
    assumption and must not exist. (2) Decisions 12 and 14 together allow **overtaking of a parked row**: once a row
    is parked the gate no longer waits for it, so later events of its key are published first.
13. **A row is marked published only after its send returned.** A failed send records the error and the attempt on its
    row, commits the rows sent before it and stops the pass; the relay then waits with exponential backoff from
    `OUTBOX_RELAY_INTERVAL` up to 30 seconds. Stopping at the first failure is what keeps a broker that is away
    from costing the 15 second send deadline once per row.
    - **Crash bound.** A crash between a send and its mark republishes the row with the same id: delivery is
      at-least-once and consumers dedupe on `id`. The fleet's claim transaction spans the sends, so the marks of
      the whole claimed batch die with the process: a crash repeats **up to `OUTBOX_BATCH_SIZE` messages** (100 by
      default), each with the id of its first copy. A test kills a relay after the third of eight sends and counts
      the duplicates.
    - **A refusal is not a transient failure.** The stop-at-the-first-failure rule has a cost when the row itself is
      the problem: retried as a transient failure, one row the broker refuses for ever (a 2 MiB value) stalls every
      key until it reaches the cap, which at the defaults (500 ms interval, 30 s backoff cap, cap 20) is
      0.5 + 1 + 2 + 4 + 8 + 16 + 14 x 30 = **451.5 seconds**. So the sink marks the answers that concern the message
      itself (message size too large, invalid message, invalid message size, record list too large, a message with no
      topic) as `events.ErrUndeliverable`; with a cap, the relay records the error on the row, **puts its attempts at
      the cap at once**, logs it once at ERROR and carries on with the other keys of the same pass, which the
      claim gate guarantees are other keys. Without a cap (`OUTBOX_MAX_ATTEMPTS=0`) there is nothing to park at and a
      refusal is retried like any failure.
14. **The attempt cap.** After `OUTBOX_MAX_ATTEMPTS` failed sends (default 20, `0` unlimited), or at once for an
    undeliverable one (decision 13), a row is **parked**: no longer claimed, logged once at ERROR with its id, topic,
    type and key, and kept with its `last_error`. The later events of its key are published without it
    (decision 12), so a shift's cancel is not held back for ever by one undeliverable earlier row. The price:
    - **Overtaking is safe only for a consumer that guards by version.** Every payload carries the shift's monotonic
      `version` and `ShiftCancelled` is terminal, so a consumer that keeps the highest version per shift (see the
      consumer obligation below) refuses the old row when it arrives late. A consumer that applies events in receive
      order would be corrupted by overtaking.
    - **A re-armed row can arrive after newer ones.** The operator who re-arms a parked row publishes an old event
      after the events that overtook it; the same version guard makes that harmless.
    - **The operator sees it.** `workforce_scheduling_outbox_parked` counts the unpublished rows at or past the cap
      (it is `0` when the cap is off). To list them:
      `SELECT id, event_type, key, attempts, last_error, created_at FROM outbox_events WHERE published_at IS NULL AND attempts >= <cap> ORDER BY id;`
      To re-arm one after fixing the cause:
      `UPDATE outbox_events SET attempts = 0 WHERE id = <id>;` (the relay picks it up on its next pass).
15. **The producer.** kafka-go, acknowledged by all in-sync replicas, synchronous, the hash balancer on the key, a
    10 millisecond batch timeout (the relay sends one row per call), two attempts per call. kafka-go has no idempotent
    producer; a duplicate caused by a retry is the same at-least-once case as a crash and carries the same id.
    Auto-creation of the topic is allowed as in the fleet, but the topic is **pre-created** with the infrastructure,
    before the first sync (see `docs/before-first-release.md`): a group consumer that starts before its topic exists
    is never assigned its partitions.
16. **Shutdown order.** After the HTTP drain: the relay stops claiming and finishes the send in flight (its row is
    marked before it returns; the rows after it stay for the next pass), the Kafka writer closes, the purge loops
    finish their pass, and the pool closes last.
17. **Boot.** `KAFKA_BROKERS` is required: a missing value is a boot error naming it, before the listener binds, as the
    fleet rule says (there is no mode that runs without a broker). The other variables are `OUTBOX_RELAY_INTERVAL`
    (default `500ms`), `OUTBOX_BATCH_SIZE` (default 100), `OUTBOX_MAX_ATTEMPTS` (default 20) and `OUTBOX_RETENTION`
    (default `168h`). No sibling reads SASL or TLS variables, so none is added.
18. **`/readyz` stays Postgres only.** The outbox absorbs a broker outage; taking the API out of service because Kafka
    is away would turn a delay in publishing into an outage of the calendar. The signal for a stuck relay is the
    metrics: `workforce_scheduling_outbox_pending`, `workforce_scheduling_outbox_parked`,
    `workforce_scheduling_outbox_oldest_unpublished_age_seconds`, and the counters `workforce_scheduling_outbox_published_total`, `..._failed_total` and `..._purged_rows_total`, and the loop counters `workforce_scheduling_outbox_relay_passes_total` and `..._purge_passes_total`, which count every finished pass (empty or failed ones too): they move while the loop is alive, and a test or an operator waits for them instead of sleeping.
19. **Retention.** A bounded purge deletes published rows older than `OUTBOX_RETENTION`, in batches of 500, at most 100
    batches a pass, on the loop of the idempotency purge (`IDEMPOTENCY_PURGE_INTERVAL` paces both). An unpublished row
    is never deleted, whatever its age.

### The contract

20. **AsyncAPI 3.0.** `apis/asyncapi.yaml` declares the channel, both messages with their schemas and examples, the
    envelope attributes and the key. `make api-lint` and the CI job lint it with `.spectral.asyncapi.yaml`; the
    `spec-breaking` job diffs it with `scripts/harness/asyncapi_breaking.py`. Both messages carry
    `x-no-consumer-reason`: warehouse-planning and workforce-management are the intended consumers (ADR 0003) and
    have not declared the types yet.
21. **The producer contract is tested.** Every event the domain raises, encoded from real aggregates, is validated
    (envelope and `data`) against the schemas of the spec; the examples of the spec equal the golden envelopes; the
    spec lists exactly the events the domain declares and the encoder encodes; a sensor fails when a domain event has
    no encoder. The Kafka headers every message carries (`content-type`, `traceparent`, `tracestate`) are declared on
    the messages, every key the encoder emits in `data` is declared in the schema and every required one is emitted
    (the schemas stay open to additive fields: no `additionalProperties: false`), and the examples carry distinct
    event ids.

### What a consumer must do

22. **The consumer obligation.** Neither consumer exists yet; the requirement lands on the change that adds each one:
    - **Dedupe by event id.** Delivery is at-least-once (decision 13), so the same `id` can arrive more than once.
    - **Keep the highest `version` per `scheduled_shift_id`** and never apply events by receive order or receive
      time: overtaking (decision 14) and late re-armed rows make receive order unreliable, `version` is not.
    - **Tombstone a cancel that arrives first.** `ShiftCancelled` carries the site, the date, the code and the
      version, so a consumer that has never seen the shift records it as cancelled at that version, and a later
      `ShiftScheduled` of a lower version is refused. `ShiftCancelled` is terminal: no higher-versioned
      `ShiftScheduled` follows it (the domain refuses a reschedule of a cancelled shift).

## Consequences

- Before the first release: the topic `warehouse.workforce-scheduling.events` is created in the infrastructure
  repository with **8 partitions and replication factor 1** (the platform default; with a replication factor of 1,
  `acks=all` adds no replica durability on this cluster but is the right setting on a real one), **before the first
  sync**, because a group consumer started before its topic exists is never assigned. A fixed partition count keeps
  a shift in order (the hash of the key picks the partition); the count is **never changed without the fleet's
  partition scale-up procedure**, because changing it moves keys between partitions in the middle of a shift's
  events. The chart renders the new variables and its grace period covers the relay's stop, and an alert watches the
  oldest unpublished age, the failed counter and the parked gauge.
- A broker that is down grows the outbox and delays publishing; nothing is lost and nothing is published twice beyond
  the at-least-once case. A consumer that cannot tolerate a duplicate dedupes on the CloudEvents `id`.
- Moving the sends out of the claim transaction is a fleet-level redesign; this service follows the fleet shape until
  that decision exists.
- A new domain event needs an encoder, a schema and a message in the spec in the same change, or the sensors fail.

## Related

- [ADR 0003](./0003-local-copies-consumed-contracts-and-event-catalogue.md): the event catalogue this change builds.
- [ADR 0006](./0006-application-layer-and-ports.md): the `EventSink` port and the unit of work.
- [ADR 0007](./0007-postgres-persistence.md): the Postgres adapter the writer joins.
- [ADR 0008](./0008-rest-surface.md): the idempotency middleware whose unit of work carries the outbox rows, and the
  discard sink this ADR replaces.

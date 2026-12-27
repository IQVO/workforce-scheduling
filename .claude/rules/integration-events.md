---
paths:
  - "internal/adapters/**/kafka/**"
  - "internal/adapters/outbound/events/**"
  - "apis/asyncapi*"
---

# Cross-service integration events (Kafka)

This service PUBLISHES and CONSUMES. Topics: `warehouse.workforce-scheduling.events` (integration) and
`warehouse.workforce-scheduling.analytics` (consumed only by its own analytics projector). The planned catalogue
is ADR 0003.

## Events: CloudEvents 1.0 is MANDATORY

Every Kafka message this service produces or consumes (integration
`warehouse.<ctx>.events` AND analytics `warehouse.<ctx>.analytics`) is a
CloudEvents 1.0 event in structured content mode. This is a hard fleet rule,
not a preference — there is nothing to "choose" here:

- No flat envelope (`event_id`/`event_type`/`occurred_at`), no dual-write,
  no dual-read, no envelope toggle env var (`EVENT_ENVELOPE_MODE` is gone
  fleet-wide). `internal/architecture/fitness_test.go`'s
  `TestNoEventEnvelopeToggleOrFlatEnvelope` fails CI on any of them.
- Build/validate/(un)marshal with `github.com/cloudevents/sdk-go/v2/event`
  (latest v2) via ONE helper package,
  internal/adapters/kafka/cloudevents/ — copy it from this template's
  `templates/cloudevents/cloudevents.go.tmpl` (+ its test) and change only
  the per-repo constants. Transport stays `segmentio/kafka-go` (no sdk-go
  protocol/client packages, no hand-rolled CloudEvent structs).
- Every produced message carries the Kafka header
  `content-type: application/cloudevents+json; charset=UTF-8`
  (`cloudevents.ContentTypeHeader()`), next to the W3C trace headers
  (`traceparent`/`tracestate` stay in headers, never duplicated into
  extension attributes). Message key = aggregate id, `kafkago.Hash{}`
  balancer.
- Required attributes: `specversion=1.0`; `id` (UUID v4 minted ONCE per
  domain event and persisted with the outbox row, so redelivery carries
  the same id); `source=/warehouse/<repo>`; `type`; `subject` (aggregate
  instance id, never empty); `time` (domain occurred-at, UTC);
  `datacontenttype=application/json`;
  `dataschema=urn:warehouse:<repo>:<events|analytics>:<EventName>:v<N>`.
  No custom extension attributes without an ADR.
- `type` = `com.warehouse.<subdomain>.<bounded-context>.<entity>.<EventName>`
  (this repo's prefix is
  `com.warehouse.wms.workforce-scheduling`). The SAME `type` names the
  occurrence on both the integration and the analytics topic; `dataschema`
  names the payload shape. Breaking payload change => new `.v2` type + new
  dataschema version, never mutate an existing one.
- Consumers decode with `cloudevents.Decode` (validates), dispatch on the
  FULL `type` string (never a short name or suffix match), ignore unknown
  types, read `time`/`subject` from attributes and the payload via
  `DataAs`, dedupe on `id`, and DLQ/skip — WARN log + commit past, never
  crash, never block the partition, never fall back to parsing a legacy
  shape — anything that fails CloudEvents validation.
- Tests: a golden exact-JSON test per published `type` (all attributes +
  the `content-type` header); a legacy-flat-message-rejected test per
  consumer; Kafka integration tests via testcontainers only.

Full standard, subdomain table and the fleet's cross-service type
catalogue: warehouse-docs docs/strategic-design/event-standard-cloudevents.md.
Record it in this repo as its own ADR "CloudEvents 1.0 as the mandatory
event envelope" under docs/docs/adr/.

### Published types

`warehouse.workforce-scheduling.events` (integration), built and golden-tested (ADR 0009). One message per event; the
Kafka key and the CloudEvents `subject` are the id of the aggregate (the `scheduled_shift_id` of a shift, the
`associate_id` of a work profile, the `site` of a work rule policy, the `site/from/to` of a work schedule's publication, `site/from/to/associate_id` for its assignment events); `dataschema` is
`urn:warehouse:workforce-scheduling:events:<EventName>:v1`. The analytics topic carries no calendar fact (ADR 0003).

| `type` | raised when |
| --- | --- |
| `com.warehouse.wms.workforce-scheduling.shift.ShiftScheduled` | a shift is scheduled, and again after every change to its window or breaks (the full state; keep the highest `version`) |
| `com.warehouse.wms.workforce-scheduling.shift.ShiftCancelled` | a shift is cancelled |
| `com.warehouse.wms.workforce-scheduling.associate.QualificationGranted` | a qualification is granted or renewed (its window, `valid_until` omitted when it never ends; keep the highest `version` per associate and name) |
| `com.warehouse.wms.workforce-scheduling.associate.QualificationRevoked` | a qualification is revoked (no window; a revoke that arrives first is a tombstone). Registering a profile and changing its contract raise nothing, so versions are not consecutive (ADR 0011) |
| `com.warehouse.wms.workforce-scheduling.workrulepolicy.WorkRulePolicyChanged` | a site's work rules are defined or changed (the full state: five values, `version`; keep the highest `version` per site; the key and `subject` are the site). Values equal to the stored ones raise nothing (ADR 0012) |
| `com.warehouse.wms.workforce-scheduling.schedule.SchedulePublished` | a work schedule is published (site, period, `version`, assignment count); an `AssociateScheduled` per assignment follows at the same version (ADR 0013) |
| `com.warehouse.wms.workforce-scheduling.schedule.AssociateScheduled` | an associate is put on a shift: once per assignment of a publication and once per assignment added to a published schedule (the window in UTC, the intended path, `late`; keep the highest `version` per schedule, associate and shift). A draft raises nothing (ADR 0013) |
| `com.warehouse.wms.workforce-scheduling.schedule.AssociateUnscheduled` | an assignment of a published schedule is removed (same keys; one that arrives before its `AssociateScheduled` is a tombstone) (ADR 0013) |
| `com.warehouse.wms.workforce-scheduling.coverage.CoverageGapDetected` | the gap between the heads a labour plan requires and the heads of the published rosters changes for a scheduled shift and a path (`site`, `scheduled_shift_id`, `path_id`, `required_heads`, `published_heads`, `gap_heads` (0 when it closes), `required_version`, `version`, `occurred_at`; key and subject `site/scheduled_shift_id/path_id`; raised only when the gap differs from the last one announced; keep the highest `version` per shift and path: versions increase and are not consecutive) (ADR 0014) |
| `com.warehouse.wms.workforce-scheduling.adherence.ScheduleAdherenceMissed` | an assignment of a published schedule becomes `late` or `no_show` (`site`, `scheduled_shift_id`, `associate_id`, `outcome`, `scheduled_start`, `minutes_late`, `version`, `occurred_at`; key and subject `site/scheduled_shift_id/associate_id`; never twice for one status of one row, never for a miss found more than 24 hours after the start, and only where the attendance facts are collected; keep the highest `version` per shift and associate: versions increase and are not consecutive; an opaque associate id, no name, wage or score) (ADR 0016) |
| `com.warehouse.wms.workforce-scheduling.timeoff.TimeOffApproved` | a time off request is approved (`site`, `time_off_id`, `associate_id`, `from`, `to` (UTC, `to` excluded), `reason_code` (a code of a closed list), `version`, `occurred_at`; key and subject `site/associate_id`; keep the highest `version` per `time_off_id`). Requesting, declining and cancelling raise nothing, an approved request that is cancelled included: no event ends a window (ADR 0018) |
| `com.warehouse.wms.workforce-scheduling.flexoffer.FlexOfferOpened` | a flex offer (VET over a gap, VTO over a surplus) is opened (`site`, `flex_offer_id`, `scheduled_shift_id`, `path`, `kind`, `heads_offered`, `heads_accepted`, `version`, `occurred_at`; key and subject `site/scheduled_shift_id/path`; keep the highest `version` per `flex_offer_id`). No associate id is in it (ADR 0019) |
| `com.warehouse.wms.workforce-scheduling.flexoffer.FlexOfferAccepted` | an associate takes one head of an offer (the same fields, `heads_accepted` the count so far; the roster events say who works the shift). A replay raises nothing (ADR 0019) |
| `com.warehouse.wms.workforce-scheduling.flexoffer.FlexOfferClosed` | an offer ends (the same fields and `reason`: `FILLED` when the last head was accepted, or `GAP_CLOSED`, `SURPLUS_GONE`, `SHIFT_CANCELLED`, `SHIFT_RESCHEDULED`, `WITHDRAWN`, `WINDOW_ENDED`). The last head raises `FlexOfferAccepted` and then this one, a version higher (ADR 0019) |

A new domain event needs, in the same change: an encoder in `internal/adapters/outbound/events`, a golden envelope, its
schema and message in `apis/asyncapi.yaml`, and a row here; `TestEveryDomainEventHasAnEncoder` and the AsyncAPI drift
test fail otherwise. Events leave only through the outbox (`postgres.OutboxWriter`) and the relay in `cmd/api`.

### Consumed types

ADR 0003 names the planned consumed events (`LabourPlanCommitted`, the two attendance events, the process-path
catalogue). The EXACT `type` string is copied byte-identical from the producer's AsyncAPI in the PR that adds the
consumer, never from memory. The producer's AsyncAPI is pinned verbatim next to the consumer and listed in
`contracts/pinned.json`; its own examples drive the contract test (ADR 0014). Every consumed message is ALSO declared in
`apis/asyncapi.yaml`: tag `consumed`, its own channel (the producer's topic) whose operations are `receive` and tagged
`consumed`, the pinned `type`, `source` and `dataschema` as constants and only the data fields the consumer reads (a field
the producer may omit is not required). A change there is a warning of the spec-breaking gate, never a failure. The
sensors `TestEveryConsumedMessageIsThePinnedProducers` (declaration equals the pin, every producer example satisfies it) and
`TestAsyncAPIListsExactlyTheEventsTheDomainRaises` ("every channel not tagged consumed is the one topic this service writes")
enforce it.

| `type` | topic | producer |
| --- | --- | --- |
| `com.warehouse.wes.warehouse-planning.labourplan.LabourPlanCommitted` | `warehouse.warehouse-planning.events` (dead letters: `.dlq`) | warehouse-planning. Key and subject `site_id/shift_id/path_id`, dataschema `urn:warehouse:warehouse-planning:events:LabourPlanCommitted:v1`. Consumer group from `LABOUR_PLAN_CONSUMER_GROUP` (off unless set); every other type of the topic is ignored; version-guarded copy, dedupe on the `id` in the unit of work of the apply (ADR 0014) |
| `com.warehouse.wes.workforce-management.associate.AssociateShiftStarted` and `...AssociateShiftEnded` | `warehouse.workforce.events` (dead letters: `.dlq`) | workforce-management. Key and subject the associate id, dataschemas `urn:warehouse:workforce-management:events:AssociateShiftStarted:v1` and `...AssociateShiftEnded:v1`, data `associate_id` and an optional `site_code` (a fact without one is kept and feeds no row). Consumer group from `ATTENDANCE_CONSUMER_GROUP` (off unless set); every other type of the topic (`ShiftPlanCommitted`) is ignored; dedupe on the `id` in the unit of work of the apply (ADR 0016) |

## Consumer group id

If this service consumes Kafka: state where the consumer group id comes
from. It MUST be env-configurable, never a hardcoded string literal --
`internal/architecture/fitness_test.go`'s
TestKafkaConsumerGroupNeverHardcodedInline enforces this (a real incident:
wes-work-planning's hardcoded group id let a locally-run e2e-tests process
silently collide with the live in-cluster Deployment's consumer group on
the shared fleet Kafka broker).

If this consumer replays from FirstOffset on every start to build an
in-memory read model (rather than resuming from a committed offset), the
group id must additionally be UNIQUE PER PROCESS INSTANCE (hostname+PID+
timestamp), not just configurable -- see HARNESS.md's Kafka section for
why a shared group breaks that pattern specifically.

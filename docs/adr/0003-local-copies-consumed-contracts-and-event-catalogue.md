# ADR 0003: Local copies, consumed contracts and the event catalogue

## Status

Accepted (2026-12-19). The catalogue lists planned types; each moves to "built" in the PR that ships it.

## Context

Fleet rules: CloudEvents 1.0 on every Kafka message, no REST or MCP call to a sibling, transactional outbox,
at-least-once consumers that claim the event id and apply in one unit of work.

## Decision

Topics: `warehouse.workforce-scheduling.events` (integration) and `warehouse.workforce-scheduling.analytics`
(internal analytics product). Type: `com.warehouse.wms.workforce-scheduling.<entity>.<EventName>`.

Published (planned):

| Entity | Event | Integration topic | Used by |
|---|---|---|---|
| shift | ShiftScheduled, ShiftCancelled | yes | warehouse-planning, workforce-management |
| associate | QualificationGranted, QualificationRevoked | yes | workforce-management |
| work-rule-policy | WorkRulePolicyChanged | yes | workforce-management |
| schedule | SchedulePublished, AssociateScheduled, AssociateUnscheduled | yes | workforce-management |
| coverage | CoverageGapDetected (raised only when the gap changes) | yes | operators, agents |
| flex-offer | FlexOfferOpened, FlexOfferAccepted, FlexOfferClosed | yes | operators |
| time-off | TimeOffApproved | yes | operators |
| schedule | ScheduleAdherenceMissed | yes | operators |
| time-off | TimeOffRequested, TimeOffDeclined | analytics only | nobody needs them |

Consumed (all into local copies):

| From | Event | Copy |
|---|---|---|
| warehouse-planning | `LabourPlanCommitted` | required heads per site, shift and path |
| workforce-management | `AssociateShiftStarted`, `AssociateShiftEnded` (promoted to its integration topic first, plan move M5) | actual attendance |
| process-path-management | `ProcessPathCreated`, `Updated`, `Deactivated` | path ids for intended-path validation |

Exact `type` strings of consumed events are copied from each producer's AsyncAPI when the consumer is written,
never from memory.

## Consequences

- workforce-management must publish the two attendance events on its integration topic before the adherence
  consumer can exist (plan W0.4). Tests that count messages on that topic change with it.
- No consumer here may run before its producer's event exists on develop; each consumer PR cites the producer
  AsyncAPI commit it was written against.

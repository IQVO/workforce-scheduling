# ADR 0001: workforce-scheduling as the owner of who works which shift

## Status

Accepted (2026-12-19). Decided by the owner from the plan `2026-12-19_202254-workforce-scheduling-bc.md` in the
warehouse-systems working folder (decisions D1 to D9, see ADR 0004).

## Context

The fleet answers three labour questions and not the fourth.

| Question | Owner today |
|---|---|
| How much labour does the work need per path and shift? | warehouse-planning (`WorkloadForecast`, `LabourPlan`, `LabourPlanCommitted`; its ADR 0023) |
| Who is on which path right now, and is the path short? | workforce-management (`ShiftPlan`, `LaborAssignment`, `PathUnderstaffed`) |
| How well did people work against a standard? | labor-performance |
| Which named associates work which shift, days ahead, inside the work rules and their qualifications? | nobody |

Symptoms in the code on 2026-12-19: `shiftId` is a free string in every context and nobody owns when a shift
starts or ends (warehouse-planning derives the window from the event time and takes `shift_start` from the
caller); associate certifications arrive on every shift-start call and live on `AssociateShift`; the only work
rule is the env var `MAX_HOURS_PER_SHIFT`; availability, time off and voluntary extra or short time do not
exist.

Industry practice separates the same four questions. Manhattan and SAP EWM keep planning and shift management in
the WMS labour module; Oracle (Workforce Scheduling), Blue Yonder (Workforce Management beside Warehouse Labor
Management) and UKG (Schedule Generator) sell scheduling as a workforce product that takes labour demand from
operational systems. No vendor places scheduling in a WES.

## Decision

Introduce `workforce-scheduling` as a new bounded context in the WMS subdomain (CloudEvents type
`com.warehouse.wms.workforce-scheduling.<entity>.<EventName>`).

### Bounded context canvas

| Field | Value |
|---|---|
| Name | workforce-scheduling (ubiquitous language: Workforce Scheduling) |
| Purpose | Decide and publish which associates are scheduled on which dated shift, within the site's work rules and each associate's qualifications and availability, and show whether the schedule covers the labour the plan requires. |
| Strategic classification | **Generic subdomain**. Rostering under labour law is done the same way everywhere and a market of products exists. It is built in-house behind a vendor-shaped published language so a bought product could replace it behind an anti-corruption layer. |
| Tier | WMS: it plans over days and weeks, holds people master data and never releases or directs work. |
| Owns | Shift patterns and the dated shift calendar; the associate work profile (opaque id, home site, employment type, contracted hours, qualifications with validity); availability and time off (reason codes); work rules per site; the work schedule (draft, published, amended); coverage of required against scheduled qualified heads; VET and VTO offers; schedule adherence read model. |
| Does NOT own | The labour requirement (warehouse-planning). Path assignment, breaks as taken and understaffing during the shift (workforce-management). Standards and performance (labor-performance). Task dispatch (fulfillment-execution). Payroll, wages, timecards, hiring and HR records (external, out of the fleet). |
| Richest aggregate | `WorkSchedule` (package `schedule`). |
| Binaries | `cmd/api` first; `cmd/mcp` and a projector follow in the plan's waves. |

### Rules this context lives by

1. Associates are opaque ids. No names, contact data or pay fields; reasons are codes, never free text.
2. No REST or MCP call to a sibling. The requirement, the attendance facts and the path catalogue arrive as
   events into local copies (fleet rule `context-boundaries`).
3. Coverage gaps are a flag, never a decision. A human publishes the schedule; software proposes (a greedy
   proposal arrives in a later wave, a solver is a separate decision).
4. No individual performance score is a scheduling input (decision D6).

## Consequences

- workforce-management's qualification registry, shift window guess and work-rule env var are replaced over
  several additive steps (ADR 0004).
- A new deployable (api, later mcp and projector): pod headroom on k3s must be checked before a deploy.
- A bought workforce product, if ever adopted, replaces this context's internals behind an ACL; the published
  events stay.

## Alternatives rejected

- Extend workforce-management: it stops at the path boundary on purpose (its ADR 0002) and runs at the shift
  cadence; rosters of named people at day-to-week cadence would break that boundary and its cadence.
- Put it in warehouse-planning: planning answers how much; scheduling holds people data and a different
  lifecycle (draft, publish, amend within a notice window).
- Put it in labor-performance: standards and scoring are an LMS concern; vendors keep them apart from scheduling.

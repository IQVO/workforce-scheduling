# ADR 0023: Completing the KPIs: the overtime of a shift and the evaluated coverage

## Status

Accepted (2026-12-27). Amends ADR 0021 (the types the projector reads, the population of the coverage report and the overtime
KPI), ADR 0012 (the work rules gain one optional value) and ADR 0014 (the coverage row announces how covered it is, not only
that a gap opened or closed).

## Context

ADR 0021 shipped the KPI data product with two honest holes. The **overtime share** was not available: nothing in this service's
events said where overtime begins. And the **coverage report** covered only the keys that had announced a gap, because
`CoverageGapDetected` is raised when a gap changes and a key covered from its first computation raises nothing, so a perfectly
covered site read as an empty list and 100% could never be expressed. Both are closed here, each by a change at the producer side
of this service and a matching change in the projector, so no figure is invented and no sibling is read.

## Decision A: the overtime of a shift

1. **`regular_shift_minutes` is an optional value of the site's work rules** (ADR 0012): the length of ONE shift, in minutes, up
   to which its minutes are regular. Domain rule: absent (stored as `NULL`, `0` in the aggregate), or `60 <= regular <=
   max_shift_minutes`. It is validated in the domain (`rules.ErrInvalidRegularShiftMinutes`), mirrored by a `CHECK` of the OLTP
   table (migration `0012`: `ALTER TABLE work_rule_policies ADD COLUMN regular_shift_minutes`), and answered by the REST reads
   and the MCP reads as `null` when the site defines none. `PUT /sites/{site}/work-rules` takes it; the body is a full replace,
   so a body without it clears it, and an explicit `0` is refused (`422`, the field named). **No MCP tool is added** (the ceiling
   is 14): there is no MCP tool that sets work rules, so the planner sets the value over REST, and the two read tools answer it.
   It is a threshold, not a rule: no component enforces it, it only decides what the reports call overtime.
2. **It travels additively on `WorkRulePolicyChanged`** (same type, same `v1` dataschema, no `.v2`): the key is **absent** when
   the site defines none, never `0` and never `null`, so every message that existed is byte for byte what it was. A consumer that
   does not read it ignores it. Proof that the one consumer of the type tolerates the key is in the next section.
3. **Per shift, not per week.** A weekly overtime needs each associate's weekly sum, which is a per-associate series; the
   projection keeps none by design (ADR 0001: no individual measure is an input of the schedule and adherence stays a report).
   The per-shift form needs only the length of a shift and how many heads work it, matches the existing `max_shift_minutes` cap
   and daily regular hours. **Weekly overtime is out of scope**, and an architecture sensor makes a per-associate weekly figure
   impossible to add by accident (`TestNothingOfTheKPIsCanHoldAWeeklyOrAnAccumulatedFigureOfAnAssociate`: no name pairs a person
   with a week or an accumulation, no report statement reads the reference of an associate, no statement groups, partitions or
   orders by it).
4. **The projector computes**, per head, `max(0, shift_minutes - regular_shift_minutes)` and reports, per site, day and ISO week:
   `scheduled_minutes` (the sum of the shift minutes of the heads counted), `overtime_minutes` and `overtime_share` =
   `overtime_minutes / scheduled_minutes`. A head is a standing assignment (`present`) of a shift that stands (not cancelled). The
   length of a shift is the window of the assignment itself, `shift_end - shift_start` of `AssociateScheduled` (breaks included,
   as `max_shift_minutes` measures a shift), at most 960 minutes, **not** a nominal eight hours.
5. **The policy in effect is the one held when the assignment is projected.** `kpi_work_rules` keeps the highest version of the
   policy per site; an assignment row stores, in the statement that writes it, the length of its shift and the regular shift the
   site had at that moment (`NULL` when it had none). A policy that changes later never rewrites what was projected, and the
   report never asks the policy of the day it is read. **A replay from offset 0 in the same order lands on the same figures**
   (a differential test replays recorded streams twice and against an independent recomputation that reads the stream the same
   way). The honest limit: the order of two keys on different partitions is not fixed by the broker, so an assignment projected
   within the lag around a policy change can be read under the older policy on one replay and the newer on another; the figure of
   a window that is settled (every policy of it older than the assignments) does not depend on it. Heads projected while the site
   defined no regular shift are counted apart (`heads_without_threshold`) and are in neither minutes figure.
6. **Availability is per site.** A site that has no head counted under a regular shift in the window and defines none now answers
   `overtime.available: false`, `reason: no-regular-threshold`, `sites_included: 0` and the field it is missing, with a `null`
   share; it is never a global flag and the figure is never invented from the maximum shift. `reason` and `missing_field` are strings in every answer (the empty string when the figure is available), as they were when the figure was never available: a null would be a breaking change of the summary for a consumer that pinned it. The summary says how many sites the
   figure covers: it is a report of one site, so 1 or 0.
7. **Two lists** carry it: `GET /reports/overtime/days` and `GET /reports/overtime/weeks` (the Monday), keyset paged and bounded
   like every report, the summary being the sum of the days. The weekly list is the sum of the overtime of the days of a week, not
   an overtime of the week (stated in its description).

## Decision B: the evaluated coverage

8. **`CoverageEvaluated` is a new additive event** (`com.warehouse.wms.workforce-scheduling.coverage.CoverageEvaluated`, `v1`),
   raised through the outbox **in the same transaction as the coverage row**, with the same Kafka key and CloudEvents subject as
   `CoverageGapDetected` (`<site>/<scheduled_shift_id>/<path_id>`, so the two stay in order). Data: `site`, `scheduled_shift_id`,
   `path_id`, `required_heads`, `scheduled_heads` (the heads of PUBLISHED rosters on the path, all qualified), `counted_heads` =
   `min(scheduled_heads, required_heads)`, `version` (the version of the coverage row, the counter `CoverageGapDetected` carries
   too: consumers dedupe on the CloudEvents id and keep the highest version per key) and `occurred_at`.
9. **When it is raised.** Whenever the heads a key requires or the heads scheduled on it differ from the last evaluation: the
   first computation of a key (a fully covered key included) and every change after. The row remembers the last evaluation
   (`evaluated_required`, `evaluated_published`, migration `0013`, both `0` until one was raised). It is **not** raised when
   nothing changed (an idempotent recompute emits nothing and leaves the version and the time of the row alone), for a draft
   roster, a new version of the plan with the same heads, or a key of 0 required and 0 scheduled (it says nothing a consumer does
   not hold), and never for a plan whose site differs from the one of its shift. *Deviation from the brief's wording*: the trigger
   is the change of (required, **scheduled**) and not of (required, counted): a surplus that grows (scheduled above required) does
   not move `counted` but does move the `surplus_heads` the report shows, so it must be announced; every change of (required,
   counted) is a change of (required, scheduled), and the volume stays bounded by roster changes, not by time.
10. **`CoverageGapDetected` is unchanged**: the alert, with its consumers. A recompute that raises both writes the evaluation first,
    then the gap.
11. **The projector reads the coverage from `CoverageEvaluated`** (highest version per key wins, idempotent, replay safe) and keeps
    `CoverageGapDetected` for the alert count only: `gap_alerts`, the shifts and paths of a row whose last announcement is open.
    The population caveat of ADR 0021 (point 14) is gone: a fully covered key is in the report at 100%. A shift announced before
    this event existed shows nothing until its next recompute (the evaluation of a row never evaluated is raised once, at the
    version the row holds, by the next recompute of the key).
12. **`x-no-consumer-reason`** is declared on the new message. The one consumer today is this service's own projector, which reads
    this service's own topic; the ecosystem's orphan sensor counts as a consumer only a context that re-declares a channel it does
    not own, so the in-repo projector does not make `CoverageEvaluated` consumed. warehouse-planning and warehouse-console are the
    intended readers and the reason is deleted when one of them declares the type.

## The consumers that carry on through a rebalance

13. The labour plan and the attendance consumers now ride out a group rebalance (`RebalanceInProgress`, error 27) on a fetch and on
    a commit as the projector's consumer does, through the same helper (`consumer_rebalance.go`): one WARN naming only the topic
    and the operation, the uncommitted message redelivered and absorbed by the claim on its event id. Any other failure still ends
    the loop and the pod restarts.

## Numbers

OLTP migrations `0012` (the regular shift) and `0013` (the evaluated heads of the coverage row); analytical migration `0002` (the
projection of the work rules, the shift length and threshold of an assignment, and the gap announcements). This ADR is `0023`.

## Consequences

- A planner can define a regular shift per site and the overtime of the roster appears in the reports; a site that defines none is told so,
  with the field to set.
- `WorkRulePolicyChanged` gains an optional key and the spec gains a message: workforce-management and warehouse-planning pin this
  spec and refresh their copy; workforce-management reads `max_shift_minutes` only and tolerates the key (proof below), and each
  sibling names `CoverageEvaluated` as deliberately ignored (follow-up pin PRs; none is made here).
- The coverage report is complete from the day the producer raises the event; nothing is backfilled for rows that never change.
- One small event per coverage change goes to the topic and the outbox: bounded by roster changes.
- Weekly overtime stays out of scope: it would need a per-associate weekly sum, which this projection cannot hold.

## Proof that workforce-management tolerates the optional key

Recorded in the report of the task that made this change (the scratch worktree of workforce-management at `origin/develop` with
this repository's `apis/asyncapi.yaml` over its pinned copy; its consumer contract tests and the `WorkRulePolicyChanged` consumer
tests run against it; nothing was committed there).

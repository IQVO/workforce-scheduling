# ADR 0021: The workforce KPI data product: a projector, an analytical database and a read-only reports API

## Status

Accepted (2026-12-27).

Amended by ADR 0023: the coverage is read from `CoverageEvaluated` (point 14 is closed), the overtime share is available per site (KPI 5), and the projector reads `WorkRulePolicyChanged` and `CoverageEvaluated` too (point 9).

## Context

Planners and the console ask the same few questions of the roster: is the plan covered, how often did it change late, how many
heads did not turn up, did the voluntary extra time fill, how much of the work is overtime. The OLTP database answers none of them
cheaply (a year of coverage is a join over every shift and every labour plan) and must not be asked: a report that scans the
tables the commands lock is a report that slows a publication. The fleet's answer is the one workforce-management uses: an
analytical database written by one projector that folds the service's events, and a reports process that reads it. This ADR adds
that for this service. It reads **only this service's own topic** (`warehouse.workforce-scheduling.events`), so it needs no pin of a
sibling contract and makes no call to a sibling.

## Decision

### Three parts, two processes, two databases

1. **`cmd/scheduling-projector`** is the only writer of the analytical database. It consumes the topic in the consumer group
   `ANALYTICS_CONSUMER_GROUP` (no default) and serves only `/healthz`, `/readyz` and `/metrics` on `ADMIN_ADDR`.
2. **`cmd/scheduling-reports`** is read-only: `apis/openapi-reports.yaml`, GET only, over a pool whose every connection is pinned
   to `default_transaction_read_only=on`. It has no Kafka and never migrates.
3. **The analytical database** is a database of its own (`ANALYTICS_DATABASE_URL`), with an embedded migration set of its own
   (`migrations/analytics`, its history table `kpi_schema_migrations`). The OLTP set is untouched: the first analytical
   migration is `0001`, so no number of the OLTP set is taken (deviation from the plan's "migration 0012", reported).
4. Both binaries are built into the same image (`/app/scheduling-projector`, `/app/scheduling-reports`), as `cmd/mcp` is.

### The projection

5. **Every table is a replayable projection** of the topic: disposable. To rebuild, stop the projector, empty the analytical
   database and start it on a new consumer group id (or reset the committed offsets of the group to 0): the replay produces the same
   tables. Nothing here is a source of truth.
6. **One transaction per event**: the claim of the CloudEvents id (`kpi_consumed_events`, `ON CONFLICT DO NOTHING`) and the
   write of the fact commit together, so an event is applied once however often it is delivered, and a failure between the two
   leaves neither. A redelivery after a failed write applies again, never skips.
7. **Highest version wins** per key, whatever the order of arrival (a cancellation before the scheduling, a close before the
   acceptances, a gap that closes before the one that opened it): the guard is in the `UPDATE ... WHERE version < $n`, not in the
   consumer. The assignment keeps two versions, one for the roster fact and one for the adherence fact, which are independent
   streams.
8. **No associate in the database.** `kpi_assignments` keys an assignment by `(scheduled_shift_id, associate_ref)` where
   `associate_ref` is 32 hex digits of a SHA-256 of the associate id under a fixed label (a `CHECK` pins the shape). The hash is
   stable, so the same associate is the same row, and it is not a secret: ids that are short or guessable can be hashed again by
   whoever holds the database, so the database is as sensitive as the topic. What it buys is that the reports cannot name an
   associate whatever a query says, so a ranking or a per-associate series is impossible, not merely absent (decision 6a: no
   individual measure is an input of the schedule, and adherence stays a report).
9. **What the projector reads.** The full CloudEvents `type` and the `v1` dataschema of this service's own events:
   `ShiftScheduled`, `ShiftCancelled`, `AssociateScheduled`, `AssociateUnscheduled`, `CoverageGapDetected`,
   `ScheduleAdherenceMissed`, `FlexOfferOpened`, `FlexOfferAccepted`, `FlexOfferClosed`. Any other type of this service
   (`SchedulePublished`, `TimeOffApproved`, ...) or a later version of one of these is **committed past and forgotten**: no claim,
   no row, no dead letter. A message that is not a valid CloudEvent, or whose data breaks the contract of its fact (a field
   missing, null or of the wrong type, a date that is no day, a miss of an unknown outcome, an offer taking more heads than it
   offered), is **dead-lettered** to `<topic>.dlq` with its cause and the loop goes on.
10. **A transient failure is retried until it passes and never dead-lettered** (backoff 500 ms to 30 s): a lost event would leave a
    figure wrong for good. A write the store refuses for its data (SQLSTATE class 22 or 23) is the only store failure that is
    dead-lettered. A shutdown that cuts a retry short leaves the message uncommitted for the next start.
11. **A rebalance is a pause.** `RebalanceInProgress` on a fetch or a commit is ridden out with one WARN naming only the topic and
    the operation, the same pattern as the other consumers (`consumer_rebalance.go`); the redelivery of an uncommitted message is a
    duplicate and applies nothing twice. Any other failure ends the loop, the process exits non-zero and the pod restarts.
12. **Logs and metrics carry no associate, no shift id and no database text** (ADR 0017): the logger is given bounded facts and
    the outcome of a message is one of a closed set (`applied`, `duplicate`, `stale`, `unknown`, `poison`, `retried`, `other`).

### The KPIs

All figures are aggregates, cut by the local date of the shift, one site per request, a window of at most 366 days.

| # | KPI | Formula | Source events | Available |
|---|---|---|---|---|
| 1 | Schedule coverage | `counted / required`, `counted = sum(min(scheduled, required))` per shift and path | `CoverageGapDetected` (required and scheduled heads), `ShiftScheduled`, `ShiftCancelled` | yes, for the shifts and paths that announced a gap at least once (see 14) |
| 2 | Schedule stability | late additions and removals per ISO week of the shift | `AssociateScheduled`, `AssociateUnscheduled` with `late` (the notice window of ADR 0013) | yes |
| 3 | Adherence | `no_shows / scheduled`, `late_starts / scheduled`, their sum, per shift date and shift code | `ScheduleAdherenceMissed`, the roster events, the clock of the reports process (a shift that has not started has no miss) | yes, where the attendance facts are collected (ADR 0016) |
| 4 | VET fill rate and VTO uptake | `filled / opened` (offers), `accepted / offered` over ended VET heads (the rate of ADR 0019), `accepted / offered` over VTO heads | `FlexOfferOpened`, `FlexOfferAccepted`, `FlexOfferClosed` | yes |
| 5 | Overtime share of scheduled hours | scheduled minutes above the regular threshold / scheduled minutes | none | **not available**: the work rules carry a weekly maximum the roster never lets a week pass and `max_shift_minutes`, and no regular threshold, so nothing in this service's events says where overtime begins. The summary answers `available: false` and names the missing field; no figure is invented from the maximum. |

13. **A rate over nothing is undefined, not zero**: a denominator of 0 answers `null` (the OpenAPI `Rate` is `number | null`), so an
    empty week never reads as a perfect one or a failed one. Coverage is in [0, 1] when the requirement is positive; the no-show and
    late rates add up to the miss rate; the summary is the SUM of the rows of every report and a rate is the ratio of the sums,
    never the mean of the rates (a property test and a contract case hold it).
14. **Population of the coverage report.** The roster raises `CoverageGapDetected` when the gap of a shift and path **changes**
    (ADR 0014); a key that was covered from its first computation raises nothing, so it is absent from the projection and the
    figure reads lower than the whole roster's. This is stated in the report's description and listed in
    `docs/before-first-release.md`; closing it needs this service to announce the first computation of every key, which is a
    change to ADR 0014 and a new version of an event, not a choice of this projector.
15. **Adherence counts started shifts only**, as of the clock of the reports process (`as_of` in the summary); the cancelled shifts
    are left out of coverage and adherence, and counted in the flex report (their offers ended `SHIFT_CANCELLED`).

### The reports API

16. `apis/openapi-reports.yaml` follows the fleet's REST guideline (R1 to R8): GET only, snake_case bodies, dates `YYYY-MM-DD`,
    lists are `{items, nextCursor}` with `limit` 1 to 500 (default 100) and a keyset `cursor` that only this service can write for
    this report and window (`400 invalid-list-query` otherwise), `site`, `from` and `to` on every report with the site written
    exactly (`400`) and a window the domain refuses `422 invalid-range`, problem documents, `503 temporarily-unavailable` with
    `Retry-After`, `Cache-Control: no-store`, no authentication. The paths live under `/reports/`, which the R7 rule exempts from
    the plural-collection check, and carry no verb.
17. **Every list is bounded** by its page; a summary is ONE statement, so it reads one snapshot, and every report is **one
    statement whatever the data holds** (a test counts them). `GET /reports/freshness` answers the CloudEvents time of the newest
    event applied and its lag, the read-model freshness field the sibling reports carry.
18. **The descriptions state the formulas and that figures are aggregates**, and a sensor reads the spec, the DTOs and the live
    answers for a name of a person, a ranking or a score (`associate`, `employee`, `rank`, `score`, `rating`, `performance`,
    `productiv`, ...) and for the ids of the associates the test seeded.
19. This spec has **no pinners yet**: warehouse-console will pin it for its report screens, and the pin is a byte copy of this file
    on `origin/develop`. A change to a figure's meaning is a breaking change and is checked by `oasdiff breaking` like the OLTP spec.

### Performance

20. The statements go through the indexes of the projection (`kpi_shifts_by_site_date`, the keys of the child tables). A test runs
    `EXPLAIN` over the repository's own SQL, through a pgx tracer, for every report at one million event rows and refuses a
    sequential scan of a big table; the statement count is constant.

## Consequences

- Reading the KPIs never touches the OLTP database; a slow report cannot slow a publication.
- The projection lags the stream by the consumer's delay; the freshness route says by how much. A stopped projector ends its
  process (the pod restarts) instead of staying Ready over a figure that no longer moves.
- A new analytical database must be provisioned by warehouse-infra (a database, a read-write role for the projector, a read-only
  role for the reports) and a consumer group registered; neither is done here (`docs/before-first-release.md`).
- The coverage figure is incomplete until the roster announces first computations (point 14).
- The overtime KPI waits for a regular threshold in the work rules; adding it is a change of ADR 0012 and of the
  `WorkRulePolicyChanged` event, and when it lands the projection gains the field and the report a figure, with the summary's
  `overtime.available` turning true.

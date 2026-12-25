# ADR 0017: Time off requests: the aggregate, the rule it adds to the roster and the one event it raises

## Status

Accepted (2026-12-25).

## Context

The work schedule (ADR 0013) refuses an assignment for the reasons it knows: the shift, the profile, the site, the
qualification, a window the associate is `Blocked` in, a double booking and three limits. The `Blocked` seam was written to
be filled later by "a later one reads approved time off", and until now `availability.NoTimeOff` answered that nobody was
ever blocked. ADR 0003 planned `TimeOffApproved` for operators and said the requested and declined events would stay inside.

This ADR adds the `TimeOffRequest` aggregate: an associate asks to be away for a window, a planner approves, declines or
cancels the request, and an approved window keeps the associate off the roster. It builds on 0009 (events and the outbox),
0013 (the roster, its facts and its lock discipline) and 0015 (the MCP tool ceiling) and changes none of their rules; where
it adds to a list of 0013 it says so in the section "Additions to ADR 0013" below, which is the only place that list is
extended.

## Decision

### The aggregate

1. **`TimeOffRequest`** (package `internal/domain/timeoff`): an `id` (a UUID version 7 minted here), a `site` (where the
   request was made), an `associate_id` (opaque), a window, a reason code, a state and a `version`. The domain reads no clock
   and calls nothing: every command receives the time and the facts it is judged by.
2. **The window is two instants** `[start, end)` in UTC, whole minutes, the end after the start, at most 366 days and inside
   the years 2000 to 2100. It is entered as two instants, or as dates in a zone (`from_date`, `to_date` both included, and the
   IANA `zone`): the window then runs from the start of the first day to the start of the day after the last, through the
   same DST rules the calendar uses (`calendar.LoadZone` and `calendar.WallInstant`, exported for this): a midnight that is
   repeated takes the earlier instant and one that does not exist is refused. A window of 366 local days across the clock
   change that turns the clocks back lasts an hour more than 366 times 24 hours, so the bound the aggregate and the table hold
   every window to is 527100 minutes, and an instant pair is held to 366 days exactly (`MaxWindowMinutes`).
3. **The reason is a code of a closed list**: `ANNUAL_LEAVE`, `PERSONAL`, `FAMILY`, `PUBLIC_DUTY`, `STUDY`, `UNPAID`,
   `OTHER`. There is no free text anywhere and no health reason: the roster needs to know that the associate is away, not
   why, and a code that names an illness is health data this context has no use for (sick leave is `PERSONAL`). Adding a code
   is additive; a consumer skips a code it does not know.
4. **Four states and four transitions.** `REQUESTED` goes to `APPROVED`, `DECLINED` or `CANCELLED`; `APPROVED` goes to
   `CANCELLED`; nothing else moves (`409 illegal-time-off-transition`, FINAL). The `version` is one plus the decisions
   taken (1, 2, or 3 for a cancelled approval); a cancelled request keeps the approval stamp when it was approved first.
5. **The request holds nothing about the associate** beyond the opaque id: no name, wage, cost, score or contact data.

### The rule it adds to the roster

6. **An approved request blocks the roster, at every site.** The schedule aggregate does not import the time off package: the
   approved windows of the associates of a roster arrive as plain windows in the facts it is handed
   (`schedule.AssociateFact.TimeOff`). `Assign` and `Publish` both judge it (a draft that held an assignment before the
   approval is not published): a shift whose window shares a moment with an approved window is refused with the new rule
   `ErrAssignmentInsideTimeOff`, `422 assignment-inside-time-off` (RETRYABLE: cancelling the request lifts it), and on a
   publication it is a violation of `schedule-not-publishable` under the same code. Windows that only touch do not overlap.
   The check comes after the blocked windows and before the double booking.
7. **It is its own fact and not `AvailabilityPort.Blocked`.** The seam would have said only that the associate is
   unavailable, and a refusal that names its reason is worth more to a planner. `availability.NoTimeOff` stays as the seam for
   windows that are not time off (it still answers none) and is no longer where time off lives.
8. **Approving over published assignments is refused whole.** An approval is `409 time-off-overlaps-schedule` while the
   associate holds assignments of PUBLISHED schedules, at any site, whose shift overlaps the window. The problem carries
   `assignments` (the first 100: `site`, `from`, `to`, `scheduled_shift_id`, in the order of the schedule and the shift) and
   `assignment_count`. The planner removes them first with an unassignment, which is the amendment of a published schedule
   that already exists (ADR 0013); the request stays `REQUESTED` and nothing is raised. An assignment in a DRAFT does not stand
   in the way of the approval: the draft is refused when it is published.

### One order between an approval and an assignment

9. **Both take the advisory lock of the associate before they read the facts.** The save of a schedule already takes the lock
   of each associate it writes (ADR 0013); `RosterFacts.LockAssociates` takes the same lock earlier, in the lock-key order
   and in one statement, and the assign, the publish and the approval call it before they read what they judge by. The one
   that comes second waits for the first to commit and then reads what it wrote (a statement of READ COMMITTED sees every
   commit before it starts), so an approval and a conflicting assignment happen in one order only: the assignment first and
   the approval is refused, or the approval first and the assignment is refused. One order of keys taken in one statement is a
   total order, so two writers never wait for each other in a circle. The lock the approval takes is the associate's alone: it
   writes one request of one associate, so the site lock a schedule save also takes has nothing to protect here.
10. **No foreign key and no exclusion constraint** joins a request to the roster. They are aggregates saved on their own; the
    rule "no approved request overlaps a live assignment" is kept by the lock above and is held by a test that races 8 actors
    for 200 rounds and checks every round against a brute force over what is stored.

### Persistence

11. **Migration 0010 `time_off_requests`**, one row per request. The text keys are `COLLATE "C"` so the listing and its keyset
    cursor follow byte order, the order the in-memory twin uses. The CHECK constraints refuse every row the code never writes:
    the bounds of the window, the reason list, the four states, which stamp each state has (an approval stamp only on an
    approved request or a cancelled one, a decline stamp only on a declined one, a cancellation stamp only on a cancelled
    one), a version that is one plus the stamps, every stamp after the one it follows, and an update time that is the latest
    stamp. The indexes serve the reads: a partial GiST index on `(associate_id, tstzrange(window))` where the state is
    `APPROVED` serves the roster's read of the approved windows of the associates of a roster; one B-tree per listing filter
    keeps the listing in the byte order of `(site, associate_id, id)`; and a GiST index on the window serves the span filter.
    The published assignments inside a window are read through the index of the double booking constraint of migration 0007.
    A test plans the reads over 50,000 requests and fails on a sequential scan of the table.

### REST

12. `POST /sites/{site}/time-off-requests` (201 `REQUESTED`), `GET /time-off-requests` (`site`, `associate_id`, `state`, `from`
    and `to` as a span the window shares a moment with, `limit` 1 to 500, `cursor`; keyset on the bytes of site, associate
    and id), `GET /time-off-requests/{id}`, and the decisions as action sub-resources, as the roster does and for the same
    reason as ADR 0013: `POST .../approvals`, `.../declinations` and `.../cancellations` (200 with the request, no body read).
    Every `POST` takes an `Idempotency-Key`. Problems: 404 `time-off-not-found` (RETRYABLE); 409 `illegal-time-off-transition`
    (FINAL) and `time-off-overlaps-schedule` (RETRYABLE); 422 `invalid-time-off-window`, `invalid-time-off-reason` and
    `invalid-time-off-id` (FINAL). The request is a resource of its own and is not nested under the associate, so its id stands
    alone in the path.
13. **No authentication is added**, as on every endpoint of the service.

### The event

14. **`TimeOffApproved`**, entity `timeoff`, type `com.warehouse.wms.workforce-scheduling.timeoff.TimeOffApproved`,
    dataschema `urn:warehouse:workforce-scheduling:events:TimeOffApproved:v1`, on `warehouse.workforce-scheduling.events`
    through the outbox in the unit of work of the approval. Kafka key and CloudEvents subject: `<site>/<associate_id>`, so the
    decisions about one associate of one site stay in order (a site or an associate id may hold a slash: a consumer reads the
    `data`). Payload: `site`, `time_off_id`, `associate_id`, `from` and `to` (UTC, `to` excluded), `reason_code`, `version`
    and `occurred_at`. A consumer dedupes on the event id and keeps the highest `version` per `time_off_id`. A breaking change
    is a new `.v2` type.
15. **Requesting, declining and cancelling raise nothing.** ADR 0003 planned `TimeOffRequested` and `TimeOffDeclined` for the
    analytics topic only and nobody needs them; none is raised.
16. **The cancellation of an approved request is not announced, and no `TimeOffCancelled` is added.** A consumer that kept
    the approved window would need it to release the window, but this service names no such consumer today: `TimeOffApproved`
    itself has none yet (its `x-no-consumer-reason` in the AsyncAPI says so and names workforce-management and warehouse-planning as the intended readers). An
    event with no reader is a contract to keep for nothing, and a consumer that arrives can ask for `TimeOffCancelled` as an
    additive type then. This is recorded as a decision row in `docs/before-first-release.md` and the AsyncAPI description says
    in so many words that no event tells a consumer that an approved time off ended. Until it exists, a consumer must not
    cache the window longer than it needs, and may read `GET /time-off-requests/{id}`.
17. **Consumers of the new event: none yet.** It goes to the same topic as the others, so warehouse-infra has nothing to
    create or to grant.

### MCP

18. **No MCP tool is added.** ADR 0015 fixed the tool ceiling (thirteen reads and one write) and the read surface of `cmd/mcp`
    is to be trimmed, not grown; a tool for time off needs a new section of ADR 0015 and a change of the registry golden and
    the fitness test, which this change does not make. It is recorded as a follow-up row. The one MCP effect of this ADR is
    that `publish_work_schedule` can now be refused for `assignment-inside-time-off`, which its error catalogue carries with
    the same status and replay class as REST.

### Additions to ADR 0013

19. The rules `check` runs on an assignment and on a publication, in order, now include **`assignment-inside-time-off`**
    (422, RETRYABLE) between the blocked windows and the double booking, and the list of `422` problems of the roster in
    ADR 0013 reads, from this ADR on: `no-work-profile`, `home-site-mismatch`, `qualification-missing`,
    `associate-unavailable`, `assignment-inside-time-off`, `rest-rule-broken`, `weekly-minutes-exceeded`,
    `consecutive-days-exceeded`, `shift-not-schedulable`. The facts a roster reads for its associates gain the approved
    windows, read in the unit of work of the write after the associates are locked.

### What does not change

20. Adherence and the coverage are not inputs of the time off and the time off is not an input of either: the domain
    packages `coverage`, `adherence`, `schedule`, `rules`, `profile` and `calendar` do not import the time off package, the
    time off package imports only the shared kernel and the calendar's zone rules, and the use cases of the three never name
    each other's ports (`TestNoDomainPackageButTheTimeOffImportsTheTimeOff` and its three siblings). The time off request
    holds no wage, cost or performance field.

## Consequences

- A planner can say that an associate is away and the roster believes it, at every site, at assignment and at publication,
  with a refusal that names the reason. Cancelling the request frees the window the moment it commits.
- An approval over a published roster costs the planner an unassignment first, which is an amendment announced as
  `AssociateUnscheduled`: the approval is never silent about the people it displaces.
- The assign, the publish and the approval take the associate lock one more time, earlier. The footprint is one statement
  with a lock per associate of the roster and is held to the end of the transaction, as the save of a schedule held it.
- A consumer of `TimeOffApproved` cannot learn from the stream that a window ended. That is a known gap and it is written
  down, not a defect to find later.
- `time_off_requests` has no retention and no purge; rows are small and the table is bounded by the requests of the
  associates, but nobody owns the decision (a row in `docs/before-first-release.md`).

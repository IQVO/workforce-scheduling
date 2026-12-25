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

### One order between an approval and what rests on it

9. **Two locks, both advisory, both held to the end of the transaction, and a publication takes ONE.**
   - *The lock of the associate*, the key `work_schedule_associate:<id>` the save of a schedule already takes (ADR 0013),
     taken by `RosterFacts.LockAssociates` in the lock-key order and in one statement. An **assignment** and an **approval**
     take it BEFORE they read the facts.
   - *The lock of the decisions*, the key `work_schedule_timeoff_decision`, one key for the whole service. An **approval**
     takes it EXCLUSIVELY (`LockForApproval`, `pg_advisory_xact_lock`), after the lock of its associate and before it reads the
     published assignments. A **publication** takes it SHARED (`LockForPublication`, `pg_advisory_xact_lock_shared`) before it
     reads the facts, and takes no lock of any associate.
   The one that comes second waits for the first to commit and then reads what it wrote (a statement of READ COMMITTED sees
   every commit before it starts), so an approval and a conflicting assignment, or an approval and a conflicting
   publication, happen in one order only: the assignment or the publication first and the approval is refused, or the
   approval first and the assignment or the publication is refused. Publications hold the shared lock together and do not wait
   for one another; approvals are rare and take turns. The approval takes no site lock: it writes one request of one associate.
10. **Why a publication does not lock its associates.** A first version took the lock of every distinct associate of the
    roster in one statement, up to 5000 (`ErrTooManyAssignments`): on the defaults of the production image (`max_locks_per_transaction`
    64 and `max_connections` 100, a lock table of 6400 slots shared by every service of the cluster) three publications of
    five thousand associates need 15000 slots and all but two failed with `out of shared memory`, aborting the neighbours of the
    other services too. The save of a schedule never had that cost because it locks only the associates of NEW rows (a publication
    writes none). The shared key keeps the guarantee at the price of one slot. A test publishes three rosters of 5000 distinct
    associates at once on those defaults (`TestThreePublicationsOfFiveThousandDistinctAssociatesFitTheLockTable`) and another
    pins the number of statements of a publication, which no load changes
    (`TestPublishingFiveThousandAssignmentsSendsAFixedNumberOfStatements`). Row locks on `work_profiles` (`FOR SHARE`) were the
    other way and were not taken: they write to the heap for every associate of the roster.
11. **The lock order.** Every transaction that takes locks takes them in this rank order and never goes back:
    1. the time off request row (`SELECT ... FOR UPDATE`; approve, decline, cancel);
    2. the schedule row (`GetForUpdate`; assign, unassign, publish: one schedule to a transaction);
    3. the locks of the associates, ascending by key in one statement (assign, approve; the save of an assignment takes the
       same keys again, which its own transaction already holds);
    4. the lock of the decisions (approve EXCLUSIVE, publish SHARED; no transaction takes both modes, so none upgrades);
    5. the rows the projections write after the roster (the coverage rows, then the adherence rows, in the order their own ADRs
       fix; assign, unassign, publish).
    | operation | takes, in order |
    |---|---|
    | approve | 1, 3 (one associate), 4 exclusive |
    | decline, cancel | 1 |
    | assign | 2, 3 (one associate), 5 |
    | unassign (an amendment) | 2, 5 |
    | publish | 2, 4 shared, 5 |
    | adherence recompute and the sweeper | 5 (they take the schedule rows FOR SHARE first, as before, and write no assignment) |
    A wait always goes from a lock of a lower rank to one of the same or a higher rank, and inside a rank in key order, so a
    cycle cannot close: no deadlock. A pending exclusive request on the decisions makes later shared requests queue behind it,
    which delays a publication behind an approval by the length of an approval (a few statements) and does not change the
    argument. The lock of the associate is taken by the approval before the lock of the decisions and by no transaction after it.
    No path makes an assignment live without one of these locks: `AssignAssociate` and `PublishSchedule` are the only writers
    of a live assignment (REST and the MCP publish tool call the same services), unassign only removes, the adherence work
    writes adherence rows, and a calendar reschedule changes a shift and not the window stored with the assignment (point 12).
12. **No foreign key and no exclusion constraint** joins a request to the roster. They are aggregates saved on their own; the
    rule "no approved request overlaps a live assignment" is kept by the locks above and is held by tests: a race of 8 actors for
    200 rounds that checks every round against a brute force over what is stored, a brute-force oracle over random sequences of
    the seven operations (several hundred thousand sequences, run at every change of this protocol), and tests of the keys and
    of the order the locks are taken in. It is kept over the assignment windows as STORED: a calendar `RescheduleShift` after
    publication is not re-judged (ADR 0013), so it can move a shift onto an approved window without a refusal; this ADR does not
    change that.

### Persistence

13. **Migration 0010 `time_off_requests`**, one row per request. The text keys are `COLLATE "C"` so the listing and its keyset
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

14. `POST /sites/{site}/time-off-requests` (201 `REQUESTED`), `GET /time-off-requests` (`site`, `associate_id`, `state`, `from`
    and `to` as a span the window shares a moment with, `limit` 1 to 500, `cursor`; keyset on the bytes of site, associate
    and id), `GET /time-off-requests/{id}`, and the decisions as action sub-resources, as the roster does and for the same
    reason as ADR 0013: `POST .../approvals`, `.../declinations` and `.../cancellations` (200 with the request, no body read).
    Every `POST` takes an `Idempotency-Key`. Problems: 404 `time-off-not-found` (RETRYABLE); 409 `illegal-time-off-transition`
    (FINAL) and `time-off-overlaps-schedule` (RETRYABLE); 422 `invalid-time-off-window`, `invalid-time-off-reason` and
    `invalid-time-off-id` (FINAL). The request is a resource of its own and is not nested under the associate, so its id stands
    alone in the path.
15. **No authentication is added**, as on every endpoint of the service.

### The event

16. **`TimeOffApproved`**, entity `timeoff`, type `com.warehouse.wms.workforce-scheduling.timeoff.TimeOffApproved`,
    dataschema `urn:warehouse:workforce-scheduling:events:TimeOffApproved:v1`, on `warehouse.workforce-scheduling.events`
    through the outbox in the unit of work of the approval. Kafka key and CloudEvents subject: `<site>/<associate_id>`, so the
    decisions about one associate of one site stay in order (a site or an associate id may hold a slash: a consumer reads the
    `data`). Payload: `site`, `time_off_id`, `associate_id`, `from` and `to` (UTC, `to` excluded), `reason_code`, `version`
    and `occurred_at`. A consumer dedupes on the event id and keeps the highest `version` per `time_off_id`. A breaking change
    is a new `.v2` type.
17. **Requesting, declining and cancelling raise nothing.** ADR 0003 planned `TimeOffRequested` and `TimeOffDeclined` for the
    analytics topic only and nobody needs them; none is raised.
18. **The cancellation of an approved request is not announced, and no `TimeOffCancelled` is added.** A consumer that kept
    the approved window would need it to release the window, but this service names no such consumer today: `TimeOffApproved`
    itself has none yet (its `x-no-consumer-reason` in the AsyncAPI says so and names workforce-management and warehouse-planning as the intended readers). An
    event with no reader is a contract to keep for nothing, and a consumer that arrives can ask for `TimeOffCancelled` as an
    additive type then. This is recorded as a decision row in `docs/before-first-release.md` and the AsyncAPI description says
    in so many words that no event tells a consumer that an approved time off ended. Until it exists, a consumer must not
    cache the window longer than it needs, and may read `GET /time-off-requests/{id}`.
19. **Consumers of the new event: none yet.** It goes to the same topic as the others, so warehouse-infra has nothing to
    create or to grant.

### MCP

20. **No MCP tool is added.** ADR 0015 fixed the tool ceiling (thirteen reads and one write) and the read surface of `cmd/mcp`
    is to be trimmed, not grown; a tool for time off needs a new section of ADR 0015 and a change of the registry golden and
    the fitness test, which this change does not make. It is recorded as a follow-up row. The one MCP effect of this ADR is
    that `publish_work_schedule` can now be refused for `assignment-inside-time-off`, which its error catalogue carries with
    the same status and replay class as REST.

### Additions to ADR 0013

21. The rules `check` runs on an assignment and on a publication, in order, now include **`assignment-inside-time-off`**
    (422, RETRYABLE) between the blocked windows and the double booking, and the list of `422` problems of the roster in
    ADR 0013 reads, from this ADR on: `no-work-profile`, `home-site-mismatch`, `qualification-missing`,
    `associate-unavailable`, `assignment-inside-time-off`, `rest-rule-broken`, `weekly-minutes-exceeded`,
    `consecutive-days-exceeded`, `shift-not-schedulable`. The facts a roster reads for its associates gain the approved
    windows, read in the unit of work of the write after the associates are locked.

### Behaviour that is accepted, and written down

22. **Same key, another body, is `409 idempotency-key-reused`**, as on every keyed route of the fleet (the middleware is
    shared and unchanged), not `422`. The same key with the same body replays the first answer.
23. **`from` and `to` of the listing are RFC 3339 instants only**: a date, or an offset written with an unescaped `+`, is `400`.
    There is no filter by a local day of the site zone.
24. **A request is accepted for an associate that has no profile and for a site that does not exist** (`REQUESTED`): the roster
    refuses a profile-less associate by itself, and a typo in either is harmless until an approval blocks nobody. The cursor of
    the listing accepts a JSON object with extra fields. A date window in a zone with no midnight on one of its days
    (`invalid-time-off-window`, `ErrNoMidnight`) is written as two instants, as the shift calendar does.
25. **An approval can be refused for the assignment of a cancelled shift**: a cancelled shift stays in the roster (ADR 0013), the
    refusal names it, and the planner unassigns it first like any other. A key column holds any text of at most 64 octets
    (`octet_length` is the only CHECK on the key), as `work_profiles` and `work_schedules` do (ADR 0004, 0007).

### What does not change

26. Adherence and the coverage are not inputs of the time off and the time off is not an input of either: the domain
    packages `coverage`, `adherence`, `schedule`, `rules`, `profile` and `calendar` do not import the time off package, the
    time off package imports only the shared kernel and the calendar's zone rules, and the use cases of the three never name
    each other's ports (`TestNoDomainPackageButTheTimeOffImportsTheTimeOff` and its three siblings). The time off request
    holds no wage, cost or performance field.

## Consequences

- A planner can say that an associate is away and the roster believes it, at every site, at assignment and at publication,
  with a refusal that names the reason. Cancelling the request frees the window the moment it commits.
- An approval over a published roster costs the planner an unassignment first, which is an amendment announced as
  `AssociateUnscheduled`: the approval is never silent about the people it displaces.
- The assign and the approval take the lock of their associate earlier than the save would, which is one slot of the lock
  table held to the end of the transaction. The publish takes one shared slot whatever the roster, and an approval waits for the
  publications in flight and makes the next ones wait for it, a few statements either way.
- A consumer of `TimeOffApproved` cannot learn from the stream that a window ended. That is a known gap and it is written
  down, not a defect to find later.
- `time_off_requests` has no retention and no purge; rows are small and the table is bounded by the requests of the
  associates, but nobody owns the decision (a row in `docs/before-first-release.md`).

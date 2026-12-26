# ADR 0019: Flex offers: VET and VTO driven by the coverage, accepted through the rules of the roster

## Status

Accepted (2026-12-26).

## Context

The coverage (ADR 0014) says, per scheduled shift and process path, how many heads the labour plan requires and how many the
published rosters hold: a gap when there are fewer, a surplus when there are more. Until now the only way to act on a gap was a
planner assigning someone by hand, and the only way to act on a surplus was a planner removing someone. Sites run the same thing as
a voluntary scheme: voluntary extra time (VET) offered over a gap, voluntary time off (VTO) offered over a surplus, and an
associate who says yes.

This ADR adds the `FlexOffer` aggregate. It builds on 0013 (the roster, its facts and its rules), 0014 (the coverage), 0017
(observability), 0018 (time off and the lock order) and changes none of their rules. It reuses the roster's own use cases for the
two things an acceptance does to the roster, so the rules of an assignment are written once.

## Decision

### The aggregate

1. **`FlexOffer`** (package `internal/domain/flex`): an `id` (a UUID version 7 minted here), a `site`, the `scheduled_shift_id`
   and the `path` it is about (the key of one row of the coverage), a `kind` (`VET` or `VTO`), `heads_offered`, a window, a
   reason code, a state, a close reason, a `version` and the acceptances. The domain reads no clock and calls nothing: `Open`
   receives the shift and the coverage as plain values (`Shift`, `Coverage`), as the schedule receives its facts (ADR 0013).
2. **Heads.** `heads_offered` is from 1 to 100 (`MaxHeads`). The acceptances are facts, `(associate_id, accepted_at)`, never
   changed or removed, never more than `heads_offered`, and an associate holds at most one head of an offer.
3. **The window** is `[opens_at, closes_at)`, two whole-minute UTC instants, at most 14 days, inside the years 2000 to 2100, the
   closing after now. **`closes_at` is not after the start of the shift for a VET and not after its end for a VTO**
   (`422 flex-window-after-shift`): extra time has to be taken before the shift starts, and time off can be taken until it ends.
4. **The reason is a code of a closed list per kind**, never free text: `UNDERSTAFFED`, `ABSENCES`, `DEMAND_SPIKE`,
   `PLAN_CHANGE`, `OTHER` for a VET; `OVERSTAFFED`, `LOW_VOLUME`, `PLAN_CHANGE`, `OTHER` for a VTO. The offer holds no wage, cost,
   score, performance or adherence field, and none of those is an input of who may accept it: the rules an
   acceptance meets are the roster's, which read none of them either.
5. **Three states, no way back.** `OPEN` goes to `FILLED` (the last head is accepted) or `CLOSED`; nothing leaves `FILLED` or
   `CLOSED` (`409 flex-offer-not-open`, FINAL). The `version` is one plus the heads accepted plus one when the offer ends, so
   the acceptance of the last head is two transitions (the head, then the fill) at consecutive versions.
6. **A replay is not an error.** An associate who already holds a head and asks again gets the offer as it stands (`200`,
   `replayed: true`), whatever its state now, and nothing changes or is raised. This is the idempotent replay the rule asks for;
   the `Idempotency-Key` of the route is the second layer.

### Opening: only over ground, capped by it

7. **A VET opens only over an open gap and holds at most the gap; a VTO only over a surplus, capped at it.** The coverage row is
   read in the same unit of work as the opening, `FOR SHARE` (`409 no-coverage-gap`, `409 no-coverage-surplus`,
   `409 flex-heads-above-coverage`). A row that no plan names, a plan of another site than the shift (`site_mismatch`) and a
   cancelled shift offer no ground. **One offer is open at a time for a shift and path**: a partial unique index backs a check
   that comes first (`409 flex-offer-exists`), so a second request does not depend on the coverage to be refused. An open offer
   whose window is over is closed `WINDOW_ENDED` by the request that opens the next. **What a request says by itself is judged
   before anything is done for it**: the shape, the heads, the window against now and the shift, the site and a cancelled shift
   come first (`CheckOpening`), so a request that can never be valid is a `422` whatever the state of the key and never the
   retryable `flex-offer-exists`, and an opening that is refused has closed nothing. **The row of the shift is read `FOR SHARE`
   before anything else**: a cancellation or a reschedule holds it exclusively and closes the offers it can see, so an opening
   judged by the shift as it was either commits before them (and they close it) or runs after them (and sees the shift as they
   left it): no open offer is ever committed on a shift that is cancelled.

### Acceptance: the roster decides

8. **A VET acceptance is an assignment of the published schedule** that holds the shift, to the offer's path, through
   `ScheduleService.assignIn`, the body of `AssignAssociate` extracted so that the rules are not copied: qualification valid on
   the date for the path, home site, the associate's own time (rest, week, run of days of the site's policy), no double booking,
   no approved time off at any site (ADR 0018), the shift not cancelled. It is a late change when it is inside the notice window.
   **A refusal is the roster's own: the same slug and status** (`qualification-missing`, `no-work-profile`, `home-site-mismatch`,
   `associate-unavailable`, `assignment-inside-time-off`, `rest-rule-broken`, `weekly-minutes-exceeded`,
   `consecutive-days-exceeded`, `shift-not-schedulable`: `422`; `already-assigned`, `associate-double-booked`: `409`) **and the
   offer is left unchanged**: the unit of work rolls back, so no head, no assignment and no event remain.
9. **A VTO acceptance** needs the associate to be scheduled on that shift and path (`409 associate-not-scheduled`, RETRYABLE) and
   removes the assignment through the unassignment of the roster (`unassignApply` and `changeIn`), an amendment announced as
   `AssociateUnscheduled`, late inside the notice window. A VTO is not a free pass: it only takes the associate off the roster.
10. **No published schedule, no acceptance** (`409 flex-schedule-not-published`): the schedule whose period holds the day of the
    shift must be `PUBLISHED`. A draft is the planner's private work (ADR 0013). An acceptance outside the window is
    `409 flex-offer-outside-window`, and the acceptance is also judged by the bound of the shift **as it is now** (a VET before
    its start, a VTO before its end), whatever the offer says: a belt for the braces of the reschedule below.
11. **VET and VTO are symmetric.** Both need ground in the coverage, both are capped by it, both are closed by the change that
    takes the ground (a gap closed for a VET, a surplus gone for a VTO), both end `FILLED` on the last head, both move the roster
    through a use case of the roster and not through the offer. They differ in the direction of the move (an assignment or an
    unassignment), the window bound (shift start or shift end), the reason list and who may accept (anyone the roster would assign,
    or someone who is on the shift).

### Closing: the change that takes the ground closes the offer

12. **An open offer is CLOSED by the next change of the coverage or the cancellation of the shift, inside the same unit of
    work, with a close reason, never by a read and never by a timer.** `FlexCloser` is called as the LAST step of every unit of
    work that can move the coverage of a key or cancel the shift: an assignment, an unassignment and a publication
    (`ScheduleService`), a labour plan (`RecordLabourRequirement`), the cancellation and the reschedule of a shift
    (`Service.CancelShift`, `Service.RescheduleShift`), and by an acceptance. It reads the coverage as that unit left it and closes the offers whose ground is gone:
    | change | reason | for |
    |---|---|---|
    | the gap is closed (a plan fell, an assignment came) | `GAP_CLOSED` | VET |
    | the surplus is gone (a plan rose, an unassignment) | `SURPLUS_GONE` | VTO |
    | the shift is cancelled | `SHIFT_CANCELLED` | both |
    | the shift is rescheduled and the window ends after the new bound (the start for a VET, the end for a VTO) | `SHIFT_RESCHEDULED` | both |
    | a planner withdraws it | `WITHDRAWN` | both |
    | its window is over and a change, a planner or the next offer of the key meets it | `WINDOW_ENDED` | both |
    | the last head is accepted | `FILLED` (state `FILLED`) | both |
    An offer whose heads are not all backed by the ground still stands while there is any ground: a VET for 2 heads over a gap of
    1 stays open and is closed `GAP_CLOSED` by the head that closes the gap, with one head taken. **The closing is an event**:
    each transition, opening, head and end, raises its own event once, in the same unit of work (below). The passing of the window
    alone closes nothing and **no sweeper is built**: an offer whose window is over refuses acceptances and stays `OPEN` until
    one of the above meets it (a planner's withdrawal, the next opening of the key, a change of the coverage). The reads say so
    without a writer: **`expired`** is a boolean derived when an offer is read (`GET` one, the list and the answers of the
    writes), `true` when the state is `OPEN` and the closing instant has come (`now >= closes_at`; the window excludes it), from
    the clock the use case holds. It is never stored, raises no event and is not a state; a planner's screen lists `state=OPEN`
    and drops the rows that say `expired`. A sweeper would be a second writer of rank 6 and gives nothing the flag does not. (The row of `docs/before-first-release.md` that asked is closed by this.)
13. **Closing is tested, not asserted**: a unit test of each reason, a godog scenario for the gap, the cancelled shift and a
    withdrawal, the brute-force oracle (below), and a Postgres test that a cancelled shift racing acceptances leaves no open offer.

### One order for the offers and what they rest on

14. **The offer rows are the last rank of the lock order** of ADR 0018 (decision 11), after the rows the projections write:
    1. the time off request row; 2. the schedule row; 3. the associate locks, ascending by key in one statement; 4. the lock of the
    decisions; 5. the coverage rows, then the adherence rows; **6. the flex offer rows, in one statement ordered by
    `flex_offers.scheduled_shift_id` (a uuid, compared by its bytes), `flex_offers.path_id COLLATE "C"` and `flex_offers.id`**
    (`ORDER BY ... FOR UPDATE`, every column named with its table: a bare name in an `ORDER BY` is the output column first, and
    the select list turns the ids into text). That is the byte order the domain's `Key.Compare` gives, and the order of the
    index the open offers are read from. **The row of the scheduled shift is rank 0**, before the time off request: the opening
    reads it `FOR SHARE`, the cancellation and the reschedule take it `FOR UPDATE`, and nothing of ranks 1 to 6 takes it after
    one of them (the roster and the projections read the shift without a lock).
    | operation | takes, in order |
    |---|---|
    | open an offer | 0 (the shift row, `FOR SHARE`), 5 (the coverage row of the key, `FOR SHARE`), 6 (the open offers of the key), the insert |
    | accept (VET) | 2, 3 (one associate), 4 as an assignment does, 5, 6 |
    | accept (VTO) | 2, 5 (as an unassignment does), 6 |
    | assign, unassign, publish, a labour plan | what they took before (ADR 0018), then 6 (the open offers of the keys they moved) |
    | cancel or reschedule a shift | 0 (the shift row, `FOR UPDATE`), then 6 (the open offers of the shift) |
    | withdraw | 6 (one offer) and no other lock |
    A wait goes from a lower rank to the same or a higher one, and inside rank 6 in key order, so no cycle can close. The opening
    waits on rank 0 holding nothing, then on 5 and 6 holding a rank 0 `SHARE` that only a cancellation or a reschedule wants, and
    those hold no lower rank than 0 and take 6 last. The offer
    rows being last is what lets an acceptance reuse the roster's path unchanged: the roster takes ranks 2 to 5 as it always did
    and the offers come after. `GetForUpdate` of an offer alone is never held while a lower rank is taken: the acceptance reads the
    offer without a lock, takes the schedule row, reads it again and takes the offer row last. The proof is a test:
    `TestTheOfferRowIsTheLastLockOfAnAssignmentAndTheOnlyOneOfAWithdrawal` holds the offer row in one session and shows that an
    assignment waits for it while already holding the schedule row and the coverage row, and that a withdrawal is not blocked by
    them; `TestEightAssociatesRaceForThreeHeadsOfAnOffer` (8 actors, 200 rounds) and
    `TestAnOfferAndEveryChangeOfTheCoverageNeverDeadlockOrLeaveAStaleOffer` (11 actors, 150 rounds) fail with `40P01` on any other
    order. `TestAnOpeningRacingACancellationNeverLeavesAnOpenOfferOnACancelledShift` holds the coverage row, starts an opening,
    cancels the shift and lets go; `TestFlexHunt` (8 actors, 200 rounds, with an opening, a cancel and a reschedule among them) finds
    no deadlock and no open offer on a cancelled shift or past its bound.
    **An offer is read in one statement** (the row and its heads from one snapshot): two statements under `READ COMMITTED` each
    take their own, and a head committed between them restored a torn offer. The offers a unit of work locks are read after the
    lock, which a writer cannot pass (`TestAnOfferIsReadInOneSnapshotWhateverCommitsWhileItIsRead`,
    `TestAWriterCannotCommitAHeadBetweenTheLockOfAnOfferAndItsHeads`).
15. **No foreign key joins an offer to the calendar or the roster**, as the coverage has none (ADR 0014): they are aggregates
    saved on their own, and the rule "an open offer stands over its ground" is kept by the closer in the unit of work of every
    change, which the oracle and the races check.

### Persistence

16. **Migration 0011 `flex_offers` and `flex_offer_acceptances`.** The text keys are `COLLATE "C"`, so the listing and its keyset
    cursor follow byte order, the order the in-memory twin uses. The CHECK constraints refuse every row the code never writes: the
    bounds of the window, the reason list of each kind, the three states, which close reason each state and kind may have, heads
    taken between 0 and offered, a version that is one plus the heads plus the end, and every stamp after the one it follows. Where
    one column can say where the end is, it does: a withdrawal and the fill come before `closes_at`, the end of the window at or
    after it. **What needs another row is kept by the code and a test, not by a CHECK, and is accepted**: the acceptance rows
    against `heads_accepted`, positions that skip a number, and a plan or a roster that backs the offer (no foreign key, decision
    15). A
    partial unique index on `(scheduled_shift_id, path_id) WHERE state = 'OPEN'` keeps one open offer per key and serves the read
    of the open offers of a key or a shift; one B-tree per listing filter serves the listing. The primary key of the acceptances
    keeps an associate to one head and `(offer, position)` is unique. A test taps the statements the repository really sends and
    plans every combination of the five filters, with and without the cursor, over 50,000 offers: no sequential scan and no sort
    (a listing of one shift may sort that shift's few offers); another refuses the first bad row of each CHECK by name.

### REST

17. `POST /sites/{site}/flex-offers` (201 `OPEN`), `GET /flex-offers` (`site`, `scheduled_shift_id`, `path`, `kind`, `state`,
    `limit` 1 to 500, `cursor`; keyset on the bytes of site, shift, path and id), `GET /flex-offers/{id}` (with the heads in the
    order taken), `POST /flex-offers/{id}/acceptances` (201 with the offer when a head was taken, 200 `replayed: true` when the
    associate held one) and `POST /flex-offers/{id}/closures` (200, no body read). Every `POST` takes an `Idempotency-Key`.
    Problems: 404 `flex-offer-not-found`; 409 `flex-offer-not-open` (FINAL), `flex-offer-outside-window`, `flex-offer-exists`,
    `no-coverage-gap`, `no-coverage-surplus`, `flex-heads-above-coverage`, `associate-not-scheduled`,
    `flex-schedule-not-published` (RETRYABLE); 422 `invalid-flex-window`, `flex-window-after-shift`, `invalid-flex-kind`,
    `invalid-flex-reason`, `invalid-flex-heads`, `flex-site-mismatch`, `flex-shift-cancelled`, `invalid-flex-offer-id` (FINAL), and
    on an acceptance the roster's own refusals with their own classes.
18. **No authentication is added**, as on every endpoint of the service.

### The events

19. **Three events**, entity `flexoffer`, on `warehouse.workforce-scheduling.events` through the outbox in the unit of work of the
    transition: `FlexOfferOpened`, `FlexOfferAccepted` (with `heads_accepted`, the count so far) and `FlexOfferClosed` (with
    `reason`: `FILLED` or the close reason code). `dataschema` is `urn:warehouse:workforce-scheduling:events:<Type>:v1`. Kafka key
    and CloudEvents subject: `<site>/<scheduled_shift_id>/<path>`, so the transitions of the offers of one row of the coverage
    stay in order (a site or a path may hold a slash: a consumer reads the `data`). Payload: `site`, `flex_offer_id`,
    `scheduled_shift_id`, `path`, `kind`, `heads_offered`, `heads_accepted`, `version`, `occurred_at` and, on the closure,
    `reason`. **No associate id is in any event or any telemetry** (ADR 0017): the roster events say who works the shift. A
    consumer dedupes on the event id and keeps the highest `version` per `flex_offer_id`. A breaking change is a new `.v2` type.
20. **Consumers: none yet.** The three types carry an `x-no-consumer-reason` in the AsyncAPI that names the intended readers (the
    console and warehouse-ops-agent) and says it is removed when the first consumer declares them, as `TimeOffApproved` does. They
    go to the topic every event uses, so warehouse-infra has nothing to create or to grant.
21. **Producer pins are byte copies**: workforce-management and warehouse-planning pin this service's AsyncAPI and are stale
    until refreshed (they are not touched by this change); fulfillment-execution is not a pinner of it today and would be one when
    its own pin lands. This service's pin of workforce-management is refreshed (the copy came with develop).

### Telemetry and the KPI

22. **One counter**, `workforce_scheduling.flex_offer.transitions`, with the attributes `event` (three names), `kind` (two) and
    `reason` (the close reason code, or `none`): every value is one of a fixed list, none is an id, an associate, a site or a
    database text (ADR 0017).
23. **The KPI "VET fill rate"** is the share of the extra heads offered that were taken: over the VET offers that ended in a
    period, `sum(heads_accepted) / sum(heads_offered)`, read from `FlexOfferClosed` (`kind` `VET`, whatever the `reason`, with the
    two counts in the payload). The offer-level companion is the share of ended VET offers that ended `FILLED`:
    `workforce_scheduling.flex_offer.transitions{event="FlexOfferClosed",kind="VET",reason="FILLED"}` over the same event with any
    reason. This service computes neither: it holds no reporting, and the two inputs are in the events and the counter. A VET that
    closed `GAP_CLOSED` after one head of two counts one of two, which is the point: the gap was closed by another way.

### MCP

24. **No MCP tool is added**: the ceiling of ADR 0015 holds and a tool needs a new section there and a new registry golden. A
    follow-up row in `docs/before-first-release.md` records it.

### What does not change

25. Adherence and the coverage read model are not inputs of an offer: the offer reads the coverage row of its key through its own
    port, and the flex use cases never name the ports of the adherence (`TestAdherenceAndTheCoverageReadModelAreNeverAnInputOfAFlexOffer`).
    The domain packages `schedule`, `coverage`, `adherence`, `rules`, `profile`, `calendar`, `timeoff` and `shared` do not import
    `flex`, and `flex` imports only the shared kernel (`TestNoDomainPackageButTheFlexImportsTheFlexOffers` and its siblings). No
    flex offer type holds a wage, cost, performance or adherence field (`TestNoWageCostOrPerformanceFieldExistsInTheFlexOffers`).
    The rules `check` runs on an assignment and a publication are unchanged.

## Consequences

- A planner can say "I need two more heads for PICK before the shift" or "I can free one" and the roster does the rest, with the
  refusal of a rule the same as for a hand assignment and an offer that never outlives its ground.
- Every assignment, unassignment, publication, labour plan and shift cancellation now ends with one extra statement that locks the
  open offers of the keys it moved: an index read that finds none when no offer is open. It is rank 6, after everything the change
  already took, so it adds a wait for an offer row and nothing else to the order.
- An offer whose window is over and nothing moved stays `OPEN` and refuses acceptances, and says `expired: true` when it is read.
  A planner or the next offer closes it. A sweeper would be a second writer of the offers and is not built.
- A reschedule of a shift now ends with the same statement as a cancellation (the open offers of the shift, rank 6) and closes the
  offers whose window the new bound leaves behind.
- A VTO acceptance is final the moment it commits: the associate is off the shift. There is no "change my mind" and no
  re-acceptance; a planner assigns the associate again.
- The acceptance of a VET that closes the gap and fills the offer raises the events in the order the roster and the offer made
  them: `AssociateScheduled`, `CoverageGapDetected`, `FlexOfferAccepted` and, for the last head, `FlexOfferClosed`.
- `flex_offers` has no retention and no purge; rows are small and bounded by the offers (a row in `docs/before-first-release.md`).

# ADR 0013: The work schedule: a roster drafted in private, published all or nothing and amended in the open

## Status

Accepted (2026-12-24).

## Context

The shift calendar (ADR 0005) says which shifts exist, the work profile (ADR 0010) says who an associate is and what
the associate holds, and the work rule policy (ADR 0012) says how much a site lets one associate work. Nothing yet says
**who works which shift**. This ADR adds that roster as one aggregate, the **work schedule**, with its application
layer, its Postgres tables, its REST resources and its three events. It builds on ADR 0006 (application layer), 0007
(persistence), 0008 (REST), 0009 (events and the outbox), 0011 and 0012 and changes none of their rules.

The roster crosses every aggregate that came before it, and none of them is changed: a schedule reads the shifts, the
profiles and the policy of the site, and other schedules, and it is the first aggregate whose correctness depends on
rows it does not own.

## Decision

### The aggregate

1. **A schedule is the roster of one site for a period of 1 to 42 days**, both ends included, identified by
   `(site, from, to)`. It holds assignments, an associate on a scheduled shift, at most 5000. Its version starts at 1
   and grows by one with every accepted command; `Open` raises nothing.
2. **Draft, then published.** A `DRAFT` is the planner's private work: assigning and unassigning change it and raise no
   event. `PUBLISHED` is terminal: amendments stay in it, nothing returns it to a draft, and publishing it again is
   `ErrAlreadyPublished`. A schedule is never deleted.
3. **The aggregate reads nothing.** Every command receives the instant and the **facts** the rules are judged by as
   plain values: the shifts (site, local day, window, cancelled), for each associate the home site, the
   qualifications, the bookings in other schedules around the days being judged and the windows the associate cannot
   work, and the policy of the site (nil for a site without one). A shift or an associate missing from the facts does
   not exist. The domain imports no repository and reads no clock; the application layer fetches the facts with plain
   reads inside the unit of work.
4. **Assigning is judged by the first rule broken**, in this order: the shift is known (`ErrShiftNotSchedulable`), is of
   the site of the schedule (`ErrShiftOutsideSite`) and starts inside the period (`ErrShiftOutsidePeriod`); only then is
   it not cancelled (`ErrShiftNotSchedulable` again), so a cancelled shift of another site or another day is told
   apart by where it is, and a cancelled shift that would fit the roster is the one that is not schedulable; the
   associate has a profile (`ErrNoProfile`) based at the site (`ErrHomeSiteMismatch`), holds the qualification of the
   intended path on the day of the shift, the name compared byte for byte, case included (`ErrQualificationMissing`),
   is not blocked (`ErrAssociateUnavailable`) and is not on an overlapping shift (`ErrDoubleBooked`); then the policy:
   the rest between two shifts (`ErrRestRule`), the minutes of the ISO week (`ErrWeeklyMinutes`) and the days in a row
   (`ErrConsecutiveDays`). Windows that only touch do not overlap. Rest and minutes are elapsed time, so a night across a
   daylight-saving change counts its real length; the week and the run of days are counted on the local day the
   calendar gives the shift.
5. **Publishing is all or nothing.** The windows are first refreshed from the facts (the calendar may have rescheduled a
   shift after it was assigned), then every assignment is judged again against the whole roster and the other
   bookings. A roster with a violation is refused whole with a `NotPublishableError` that lists the first 100
   violations (rule, associate, shift, numbers only) in the order of associate, shift and rule, and counts them all;
   nothing changes and nothing is raised. On success the version moves once.
6. **Late changes.** An assignment or a removal in a published schedule whose shift starts before `now` plus the
   `publish_notice_days` of the policy is flagged `late` on its event and counted in `late_changes`. A site without a
   policy has a notice of zero days, so what is late is a change to a shift that has already started (the same
   comparison, `start < now + 0`), with or without a policy; it is not that nothing is ever late. Publication itself is
   never late.
7. **A cancelled shift stays in the roster.** The calendar cancels a shift without asking the roster (ADR 0005), and
   the roster does not listen to it: nobody is unassigned automatically. The assignment stays as history, the read
   models count it (`cancelled_assignments`), a publication refuses it (the shift is not schedulable), and the planner
   removes it with an unassignment, which in a published schedule raises `AssociateUnscheduled`. An automatic removal
   would announce, in the planner's name, a change the planner never made. While it stays, the assignment of a cancelled
   shift is still a peer of the associate's other assignments: it counts for the double booking, the rest, the minutes
   of the week and the days in a row, and its row takes part in the exclusion constraint of decision 13, so the planner
   removes it before assigning the associate to a shift that overlaps it. History is not ignored where it would let two
   rows overlap.
8. **Time off is a seam, not a feature.** `ports.AvailabilityPort.Blocked` returns the windows an associate cannot work.
   The adapter that ships returns none, so `ErrAssociateUnavailable` can only come from a later adapter. No concept of
   leave, approval or sickness enters this service.

### Application layer

The facts are plain reads of the moment the request reads them. The aggregate guarantees what the request read and
nothing about what changed after: a qualification revoked, a policy changed or a shift cancelled between the read and the
write is accepted into a draft and refused at its publication, and an amendment of a published schedule is judged once,
when it is made, and not again. The advisory locks of decision 15 stop the database double booking, not a stale rest or
weekly judgement across the seam of two adjacent periods.

9. **One use case per command.** `OpenSchedule`, `AssignAssociate`, `UnassignAssociate`, `PublishSchedule`,
   `GetSchedule`, `ListSchedules`. Every command reads the clock once, runs in one unit of work, loads the schedule
   with `GetForUpdate`, fetches the facts, calls the aggregate, saves over the version it loaded and appends the events
   it raised in the same unit; a refused command saves and appends nothing. A missing shift is `ports.ErrNotFound`, a
   missing schedule is `ErrScheduleNotFound` (also `ports.ErrNotFound`, so the REST edge tells them apart).
10. **The bookings of other schedules are read around the days being judged**, 32 days either side, which covers the
    longest run of days the policy allows (31). Reading less would let a rest or a run cross a period boundary
    unseen; reading everything would cost a roster of 5000 assignments a scan of the associate's whole history. The
    day a shift is counted on cannot change (the calendar refuses to move a shift to another date), so the reach never
    goes stale. A one-off shift takes its date from the declaring request, in the offset the instants carry: for one
    declared with an offset other than the site's, the ISO week and the run of days are counted on that date, not on the
    Monday of the zone of the site (a pattern shift takes its day from the zone of the pattern and is exact); the
    generator that declares one-off shifts should send the date of the site.
11. **The profiles of a roster are read in one statement** (`ProfileRepo.GetMany`), however many associates it holds: a
    read per associate would be one round trip each inside the transaction of a publication.

### Postgres

12. **Two tables, migration `0007_work_schedules`.** `work_schedules` (one row per schedule, `site` `COLLATE "C"`, the
    version, the late counter, three instants) and `work_schedule_assignments` (the assignment with the window as two
    `timestamptz` and the local day; the tables carry the `work_` prefix of the other aggregates'). The assignments
    reference their schedule `ON DELETE CASCADE`: they belong to the row and go with it, although no route deletes a
    schedule. The CHECK constraints repeat the domain's cheap invariants (a period of 1 to 42 days, the two statuses,
    the 64-octet limits), each pinned by a test that names the constraint that refused its first bad value. A schedule
    is read in one statement together with its assignments as one JSON array in byte order.
13. **Two EXCLUDE constraints are the database's own rules.** No two schedules of a site cover a common day
    (`work_schedules_no_overlapping_periods`: `site WITH =, daterange(from, to, '[]') WITH &&`), and one associate is
    never on two overlapping shifts in any schedule of any site
    (`work_schedule_assignments_no_double_booking`: `associate_id WITH =, tstzrange(start, end, '[)') WITH &&`).
    **Why a constraint and not a check in Go:** the aggregate of one schedule cannot see the others, and two
    requests that read, find nothing and write both pass a read-then-write check. The constraint is checked against
    rows other transactions have written, and against uncommitted ones after waiting for their outcome, so the second
    writer is refused whichever order they come in. The repository maps the constraint that refused a write to the
    sentinel of the port (`ErrScheduleExists`, `ErrScheduleOverlaps`, `ErrDoubleBooked`).
14. **`btree_gist` is required, and is a migration of its own (`0006_btree_gist`).** A gist index compares `text` with
    `=` only through that extension. It is a contrib module that ships with PostgreSQL and is **trusted** since 13, so
    the owner of the database can create it without a superuser: checked on the production image
    (`bitnamilegacy/postgresql:17.5.0-debian-12-r3`), where the owner role is not a superuser and `CREATE EXTENSION`
    succeeds, and the migrations apply, step down and apply again. The extension is a file of its own so that a role
    that may not create extensions fails on that one statement (`permission denied to create extension "btree_gist"`) and
    leaves the schedule schema untouched; the database is then dirty at version 6, and the recovery is exact:
    create the extension as the owner, `migrate force 5`, start the service (the migration is `IF NOT EXISTS`, so an
    extension that is already there is a notice). Its down migration drops the extension, which fails while an object
    depends on it. A test pins the first boot, the second boot and the recovery. Availability in the production cluster
    is a row of `docs/before-first-release.md`.
15. **No deadlock victim.** An EXCLUDE constraint is checked after the row is in the index, so two transactions that
    insert overlapping rows each see the other's uncommitted row and wait for it: the database breaks the tie with
    `40P01` and one of them dies, which the REST edge would answer as a server error (a deadlock is deliberately not a
    transient refusal there). Writers therefore take turns: an insert of a period takes an advisory lock on the site, and
    a save that writes assignment rows takes an advisory lock on **the associates of the rows it writes** (the rows of
    the snapshot not already stored exactly as they are, so an assignment locks one associate, a version bump or a removal
    none), **in the order of the lock keys**, in one statement (a total order, so a hash collision cannot invert it),
    before it writes. The loser then finds the winner's committed rows and is refused with the overlap or the double
    booking. The footprint matters because advisory locks live in the lock table of the whole cluster, sized by
    `max_locks_per_transaction` (64) times `max_connections` (100), 6400 slots shared by every service of the
    database: a lock per associate of a whole roster of five thousand would exhaust it with three open saves (out of
    shared memory, a server error). The worst case left is a publication that re-inserts every row because the calendar
    moved every shift of a roster: up to 5000 locks in one transaction. Tests pin the count of locks of a save, the
    order of the keys, the lock of the site and the lock of the row of the schedule, each failing by assertion within
    seconds when its mechanism is removed.
16. **A save is one transaction**, also outside a unit of work: the schedule row, then the assignment rows. The
    assignment rows are brought in line with the snapshot by deleting every row that is no longer there exactly as it
    is (a removed assignment, and one whose window or path changed) and inserting the missing ones, so no row is updated
    in place and a window that moves into the old window of another assignment of the associate is never refused for
    the order of the writes.
17. **`GetForUpdate` locks the schedule row with a statement of its own and reads in the next**, as the profile does
    (ADR 0011): in one statement a writer that waited would read the schedule row as the winner left it and the
    assignment rows as they were when it began, and its save would drop what the winner added.

### REST

18. **Six operations** under `/sites/{site}/work-schedules`: `POST` opens a draft (201), `GET /{from}/{to}` reads it
    with its assignments, `GET /work-schedules` lists (keyset by site in byte order, then first day; `site` and `status`
    filters; `limit` 1 to 500, 100 by default, and a larger one is `400 invalid-list-query`), and the commands are
    resources: `.../assignments` (201), `.../unassignments` (200) and `.../publications` (200 with the published
    schedule as the body). A publication takes no request body: one that is sent is not read (tested). Every POST is
    idempotent (ADR 0008). The identifiers travel as in the other contexts: associate ids and qualification names exactly
    as written, never trimmed. The names (`work-schedules`, `unassignments`, `publications`) follow the pattern the fleet
    already has (`/work-profiles`, `/work-rules`, `qualification-revocations`): a plural noun for the collection and the
    command as a resource.
19. **Statuses and replay classes.** A refusal that is a fact about the roster as it stands is a conflict, a refusal that
    is a rule judged against facts that can change is unprocessable, and the request itself is well formed in both:
    - `409 already-assigned` and `409 not-assigned`: the assignment, or its absence, is the state; repeating an identical
      command under a new key answers the state it finds instead of succeeding silently, as the other aggregates answer
      `no-change`, so the planner sees that nothing happened (the same key is replayed, never run twice).
    - `409 associate-double-booked`: a conflict between two resources, decided by the database constraint whichever
      request came first; RETRYABLE, because an unassignment elsewhere resolves it.
    - `422` for the rules (`no-work-profile`, `home-site-mismatch`, `qualification-missing`, `associate-unavailable`,
      `rest-rule-broken`, `weekly-minutes-exceeded`, `consecutive-days-exceeded`, `shift-not-schedulable`,
      `shift-outside-site`, `shift-outside-period`), RETRYABLE where state can change: the same class as
      `shift-exceeds-site-maximum` and `scheduled-shift-unknown` of the calendar, a well-formed request refused because of
      facts that can change.
    - FINAL: a schedule that exists, a period that overlaps, a publication that happened, a shift of another site or day
      and an invalid period: no route deletes a schedule and a published one stays published, and a shift keeps its
      site and day. Everything an assignment can be refused for because of state a later request can change (a profile,
      a qualification, the calendar, another schedule, an unassignment) is RETRYABLE: a refusal that rolled everything
      back costs nothing to run again.
20. **A refused publication is `422 schedule-not-publishable`** with the problem extended by `violations` (the first 100:
    `code` is the slug of the rule, `associate_id`, `scheduled_shift_id`, numbers in `detail`) and `violation_count`.

### Events

21. **Three events, facts in and events out.** `SchedulePublished` (site, period, version, assignment count),
    `AssociateScheduled` and `AssociateUnscheduled` (site, period, associate, shift, the window in UTC, the intended path
    where there is one, `late`, version). They are CloudEvents on the one topic (ADR 0009), entity `schedule`. A
    publication raises `SchedulePublished` and then one `AssociateScheduled` per assignment, all at the version the
    publication produced; an amendment raises one event at the version it produced. A consumer keeps the highest version
    per (schedule, associate, shift); an `AssociateUnscheduled` that arrives before its `AssociateScheduled` is a
    tombstone.
    **Keys.** `SchedulePublished` is keyed and subjected by the schedule, `site/from/to`; an assignment event by the
    schedule and the associate, `site/from/to/associate_id`. The outbox relay sends one row of a key per pass and keeps
    the order of a key (ADR 0009), so one key for all the events of a roster would let a publication of five thousand
    assignments leave the outbox one row per pass: measured, two events a second, forty minutes. The events about one
    associate of one schedule (an assignment, its removal, the assignment again) share a key and stay in order, which is
    all a consumer needs; `SchedulePublished` and the assignment events are independent of one another and carry the same
    version, and no order among the assignments is promised. The key is a partition key and a subject, not a reference to
    parse (a site code or an associate id may hold a slash): the fields are in the data. The change of key is a change of
    the text of the key and subject only; the payloads and the schemas are untouched.
    **Throughput.** With distinct keys a pass claims a full batch and a full batch is followed at once by another pass
    (the interval is paid only by a pass that found less), so 5001 rows take 51 passes, counted by the relay in a test;
    the publisher writes one message per call, whose wait for a batch to fill was lowered from 10 ms to 1 ms because the
    batch never fills. Measured on a real broker: a publication of the largest roster is answered in 1.7 s and its 5001
    events leave the outbox in 14 s (before: 2.8 s to answer, 85 s at 10 ms per send on distinct keys, and about 42
    minutes on the one key).
22. **A draft is silent.** Nothing in a draft is announced, and a refused or no-op command announces nothing. The
    rationale is the one of the work rule policy: what other contexts read is the plan the site works to.
23. **The associate is an opaque id and the reasons are codes**; the payloads carry no name, contact data or free text
    (ADR 0010). The AsyncAPI document names no consumer yet, and says so (`x-no-consumer-reason`), as for the other
    events whose reader is a later context.

## Consequences

- The three work rule values the calendar could not judge (rest, weekly minutes, days in a row) are enforced now, when
  an associate is assigned and again when a schedule is published; `publish_notice_days` decides which amendments are
  late. The text of the API and of the rules no longer says nobody enforces them.
- The facts are read with plain reads, without locks, inside the unit of work. Two requests can judge one associate
  against facts that the other is about to change; the one rule that matters for correctness across schedules, the
  double booking, is the database's constraint. Rest, weekly minutes and runs of days across two schedules are judged
  against what was committed when the request read, and a publication judges everything again: the planner who is
  refused at publication corrects the roster, and a roster is never published on facts older than the request.
- A draft is not locked against the calendar: a shift cancelled or rescheduled after it was assigned is found at
  publication, or kept as history after it.
- The Postgres in production must offer `btree_gist` to the role that owns the database (a row of
  `docs/before-first-release.md`); without it migration 0006 fails at boot, the service does not start, and the
  recovery is the one of decision 14.
- A publication is one transaction that writes up to 5001 event rows, and 5000 assignments is the largest roster: it is
  answered in under two seconds here. That is the bound the aggregate enforces (`ErrTooManyAssignments`), measured
  and tested, so no lower cap is needed.
- Both exclusion constraints cost an index maintained on every assignment. The sizes are small (at most 5000 rows per
  schedule, a period of at most 42 days), and the two constraints are what turns two races into one refusal each.
- An associate cannot be assigned at a site other than the home site; a worker lent to another site is a change of
  the profile's home site, not an assignment. Lending is a later decision.

## Alternatives considered

- **A check in Go before the write** for the period and the double booking. Rejected: two requests pass it together.
- **Serializable transactions** for the whole command. Rejected: it retries and aborts every roster that touches
  another, where the only shared rule is two exclusion constraints.
- **Unassign on a cancelled shift automatically**, by consuming `ShiftCancelled` or by a call from the calendar.
  Rejected (decision 7): it speaks in the planner's name and couples the calendar to the roster.
- **Locking the profiles** of the associates in a publication. Rejected: it blocks qualification changes for the length
  of a roster publication to protect a fact that is judged again at the next publication anyway.
- **Draft events** for a live planning view. Rejected for now: a draft changes with every click and no context reads it.

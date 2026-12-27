# ADR 0016: Schedule adherence: the attendance copy and whether the roster was met on the floor

## Status

Accepted (2026-12-24).

## Context

The work schedule (ADR 0013) says who is meant to work which shift and the coverage (ADR 0014) says whether that is enough
heads. Nothing says whether the associate came. workforce-management knows: it announces `AssociateShiftStarted` and
`AssociateShiftEnded` on `warehouse.workforce.events` when an associate clocks in and out at a site. This service is the
second consumer of this context (after the labour plan consumer of ADR 0014) and keeps those facts in a local copy. It sets
them against the assignments of the PUBLISHED rosters and says, per assignment, whether the associate was on time, late, a
no show or left early, so a planner sees it and downstream services hear of a miss. This ADR builds on 0003 (consumed
contracts are local copies), 0009 (events and the outbox), 0013 (the roster) and 0014 (the shape of a consumer and its
read model) and changes none of their rules.

No REST or MCP call goes to workforce-management: its facts arrive as events and nothing else.

## Decision

### What is consumed

1. **Two types of one topic.** Topic `warehouse.workforce.events`, types
   `com.warehouse.wes.workforce-management.associate.AssociateShiftStarted` and `...AssociateShiftEnded`, dataschemas
   `urn:warehouse:workforce-management:events:AssociateShiftStarted:v1` and `...AssociateShiftEnded:v1`. The topic also
   carries `ShiftPlanCommitted`; it and every other type are ignored: counted as `unknown`, committed past, never an error.
   The producer also publishes the same two names on its analytics topic with another dataschema; this consumer reads only
   the integration topic and refuses the analytics dataschema as poison.
2. **The producer's key is the contract.** The Kafka key and the CloudEvents `subject` are the associate id and equal
   `data.associate_id`; `data.site_code` is present and not empty, or absent. A message that says otherwise goes to the
   dead-letter topic.
3. **The contract is pinned, not remembered.** The producer's `apis/asyncapi.yaml` is copied byte for byte to
   `internal/adapters/inbound/kafka/testdata/workforce-management.asyncapi.yaml` and registered in `contracts/pinned.json`;
   the `pinned-contracts` job fails when it drifts from the producer's `develop`. The contract test reads the producer's own
   examples from the pin and drives them through the real decoder.
4. **The consumed events are declared in this service's AsyncAPI, tagged `consumed`**, on a channel of their own with a
   `receive` operation each, the producer's `type`, `source` and `dataschema` as constants and only the data the consumer
   reads (`site_code` is not required: the producer may omit it). `TestEveryConsumedAttendanceMessageIsThePinnedProducers`
   holds them to the pinned contract; a change to the declaration follows the pin, never the other way round.
5. **The producer has released them.** workforce-management v2.0.6 (2026-12-24) publishes `AssociateShiftStarted` and
   `AssociateShiftEnded` on `warehouse.workforce.events` (its ADR 0046) with the same `apis/asyncapi.yaml` as its `develop`,
   which is what is pinned. Deploying it, and the chart's `ATTENDANCE_CONSUMER_GROUP` and the topic
   `warehouse.workforce.events.dlq` (warehouse-infra), come before this consumer is turned on anywhere; an older producer
   publishes nothing, which is why the group is also the switch of the judgement (decision 10).

### The copy

6. **One row per CloudEvents id.** `attendance_records` (migration 0009) keeps `event_id` (primary key), the associate and
   the site as opaque bytes (`COLLATE "C"`), the kind (`started` or `ended`), the instant the producer stamped (UTC, to the
   microsecond) and when it was received. The id is claimed in `consumed_events` in the SAME unit of work as the copy and
   the recompute, so a redelivery is a no-op and a failed apply rolls the claim back. **A fact stamped up to one hour ahead
   of the clock of this service is applied with its instant clamped to the clock** (a skew between two clocks is not a
   malformed message, and a dead letter is lost for good: nothing replays it by itself); it is counted under the outcome
   `clamped`, and the producer's own instant is not kept. A fact more than an hour ahead is malformed: it is refused before
   the claim and dead-lettered. The recompute that follows judges it as of the clock.
7. **A fact with no `site_code` is kept and feeds no row.** It cannot be matched to an assignment (the match is by
   associate and site). It is stored with a NULL site, counted under the outcome `unmatched` and listed by
   `GET /adherence/unmatched` (the `count` of all of them and a keyset list in the byte order of the id). The producer
   omits `site_code` for rows written before it recorded the site; whether to match them by associate alone is a follow-up
   that needs an owner (docs/before-first-release.md).

### The read model

8. **One row per assignment of a published schedule.** `schedule_adherence`, keyed by (scheduled shift, associate), holds
   the site, the schedule it came from, the shift's local day and its window as two instants, the status, the matched
   start and end, `minutes_late`, `minutes_early`, the instant it was judged, a `version` that grows by one with every
   change of what the row says (none skipped), and the status last announced. A draft has none; a publication creates the
   rows `pending`. **A row is created only while its window is ahead of the instant it would be created at:** a roster
   published after its windows started, an assignment added after its window started, and the first amendment of a roster
   whose rows were never created (the migration leaves out the windows that had started: no attendance was collected before
   it) give no row for those windows, and so no event: an amendment three weeks later announces nothing. A row that exists
   goes on being judged after its window starts. The migration opens a `pending` row for every assignment of an already
   published schedule whose shift has not started.
9. **Matching.** The facts of one associate at one site are ordered by instant (a start before an end of the same instant,
   then by id). A start belongs to the assignment whose window contains it, or, when it lies before every window, to the
   window that begins next within two hours; a start after the shift ended belongs to none. An end belongs to the start
   right before it in time order, when no other fact lies between and the start is at most 24 hours older. Only the order
   of the facts counts, never the order they arrived in.
10. **Verdict, by one precedence: no show, late, early leave, on time, pending.** No start, the facts of the floor
    collected (`adherence.Config.FactsCollected`, true only where `ATTENDANCE_CONSUMER_GROUP` is set) and the clock at or past
    `start + ATTENDANCE_NO_SHOW_AFTER`: `no_show`. The first start later than `start + ATTENDANCE_LATE_GRACE`: `late`
    (exactly the grace is on time). The last end earlier than `end - ATTENDANCE_EARLY_LEAVE_TOLERANCE`: `early_leave`.
    Otherwise a start makes it `on_time` and no start yet leaves it `pending`. Minutes are whole and cut down, and both are
    kept whatever the status. A removed assignment and a cancelled shift are `cancelled` (the sweeper cancels, it does not
    judge, a row of a cancelled shift). **The flag lives in the judgement, not in the loop:** with no consumer the floor is
    silent and an absence proves nothing, so a publication, an assignment, an unassignment, a fact and a sweep all leave a
    row with no start `pending` and announce nothing, whatever the clock says; a start that did arrive is judged as ever.
11. **Recomputed, never patched.** Whatever moves a row (a publication, an amendment, a fact, the sweeper) loads the
    assignments and the stored facts around it and recomputes the rows from scratch in the same unit of work. A redelivery,
    an end that arrives before its start and a start delivered twice with different ids converge on the row the ordered
    facts give; the version tells how many times it was corrected on the way.
12. **Time-based verdicts are env now, policy later.** The three tolerances are the variables `ATTENDANCE_LATE_GRACE`
    (default 10m), `ATTENDANCE_NO_SHOW_AFTER` (60m) and `ATTENDANCE_EARLY_LEAVE_TOLERANCE` (10m), each a Go duration from 0
    to 8 hours, the no show limit above zero and not below the grace; every binary that can publish a roster reads them, and
    boot names every bad one at once. Moving them into the work rule policy of a site (ADR 0012) is a later decision; until
    then one deployment judges every site by one rule. **`cmd/mcp` also reads `ATTENDANCE_CONSUMER_GROUP`, for the flag of
    decision 10 and for nothing else**: it starts no consumer, and it must never judge an absence where `cmd/api` would not.
    The group is validated where it is read (`[A-Za-z0-9._-]`, 1 to 255 characters, surrounding blanks cut) and boot names
    the variable.

### The sweeper

13. **No fact says nobody came.** A no show is produced only by time, so `cmd/api` runs a loop (default every minute;
    `ATTENDANCE_SWEEP_INTERVAL`, from 1 second to 24 hours, `0` = off) that claims the due `pending` rows and judges them.
    **The sweeper is built only when `ATTENDANCE_CONSUMER_GROUP` is set**, beside the consumer that makes an absence mean
    something (decision 10); with the group and an interval of 0 it is off by choice. A row is claimed (`FOR UPDATE SKIP
    LOCKED`, earliest first), judged, saved and its event put on the outbox in ONE unit of work, so a replica that finds a
    row held skips it and two replicas never announce one miss twice. A claim takes the rows that are due by the no show
    limit, not the late grace. A pass drains batch after batch of at most 500 rows until no row is due or half of the
    interval has gone by (the clock is injected and read once to start, once per batch to judge at and once to see
    whether the budget is spent): 50,000 due rows take a handful of passes, not one hundred. The loop stops before the
    relay does (it writes to the outbox) and before the pool closes. `cmd/mcp` starts no sweeper.

### The event

14. **`ScheduleAdherenceMissed`**, entity `adherence`, type `com.warehouse.wms.workforce-scheduling.adherence.ScheduleAdherenceMissed`,
    on `warehouse.workforce-scheduling.events`. Data: `site`, `scheduled_shift_id`, `associate_id`, `outcome` (`late` or
    `no_show`), `scheduled_start`, `minutes_late`, `version`, `occurred_at`. Key and subject `site/scheduled_shift_id/associate_id`;
    a consumer keeps the highest `version` per row. It is edge-triggered on what was last announced for the row: raised when the status is
    `late` or `no_show` and differs from the one announced before (none, at first), never while it repeats. A no show the
    sweeper judged and a start that then arrives makes the row `late` and announces that too (an acceptable pair: the first
    is true when raised and the second corrects it; a consumer keeps the highest `version`); a row that went `cancelled` and
    is judged again as the same miss is not announced twice. **A miss is announced only while it is news:** a row that
    enters `late` or `no_show` more than 24 hours after its scheduled start (`adherence.MaxAnnounceAge`) is judged all the
    same and its `last_missed_announced` is set as if it had been announced, but no event is raised: an outage, or a first
    enable, must not burst a backlog into the planners' alerts. The column therefore says "dealt with", not "announced";
    the schema cannot tell the two apart without a new column, which the packaging record lists as an option (row 40).
    The payload carries an opaque associate id and nothing else about a person: no name, no wage, no score.
15. **Adherence is a report and never an input.** The schedule, rules, calendar and profile packages and the coverage do not
    import the adherence, and no use case that decides an assignment reads it (`TestAdherenceIsNeverAnInputOfTheSchedule`).
    A planner may act on a miss; the service never does on its own, and no performance or ranking is built from it.

### The consumer policy

16. The policy of ADR 0014 holds: a message that breaks the contract (or a write the store refuses because of the data,
    SQLSTATE class 22 or 23) goes to `warehouse.workforce.events.dlq` with the source topic, a cause cut to 512 bytes of valid
    UTF-8 and the instant, and is committed past; a failure of the environment is retried with a capped backoff and is never
    dead-lettered nor committed; a consumer that ends on its own is counted on its own series and makes the process exit so
    the pod restarts. The group is `ATTENDANCE_CONSUMER_GROUP` (off when unset; it must be a name of A-Z a-z 0-9 . _ -).
    **Replaying the dead-letter topic.** A dead letter is the raw value and the key of the message, plus the source topic,
    the cause and the instant as headers; it carries no claim, because a poison message is refused before the claim. To
    replay one after the cause is fixed (the producer's clock, a contract the pin now matches), produce the raw value back
    onto `warehouse.workforce.events` with the same key: it is applied once, a replay of an id that was applied is a
    duplicate, and the order of replay does not matter (decision 11). Nothing replays by itself. Alert on the end offset of
    the dead-letter topic and on `workforce_scheduling_attendance_messages_total{outcome="poison"}`; a `clamped` count that
    keeps growing says a clock runs ahead.

### The reads

17. `GET /adherence`, `GET /adherence/{scheduled_shift_id}/{associate_id}` (404 `adherence-not-found`, RETRYABLE: the row
    appears when a schedule is published) and `GET /adherence/unmatched`, with the edge rules of the coverage reads and no
    mutation verb. **MCP: not done.** Three more reads would break the tool ceiling ADR 0015 set and need a new section of
    that ADR; the follow-up is recorded in docs/before-first-release.md.

## Consequences

- A shift is judged from the producer's clock and ours. A producer that stamps events late makes a late start; a service
  clock that runs ahead makes a no show sooner. The tolerances are the only softening, and they are global. A fact stamped
  ahead of our clock by up to an hour is applied at our clock (decision 6): the producer's real instant is not kept.
- The sweeper's cost is one index range over the `pending` rows whose window began; the lock footprint of every other
  recompute is the rows of one associate (a fact) or one schedule (a publication or an amendment), taken in one order.
- The attendance copy grows with the floor: one row per event and one `consumed_events` row per id, and nothing purges
  them yet. Measured on PostgreSQL 17: 1,000,000 attendance rows are 242 MB with both indexes, 500,000 adherence rows are
  325 MB; at 5,000 associates that is about 0.9 GB a year. Nothing reads a fact older than 72 hours around a window, so it
  is storage and vacuum cost, not latency. The owner and the retention number are open (docs/before-first-release.md,
  the batch purge is designed there and not built): the report (`schedule_adherence`) is kept.
- workforce-management v2.0.6 (2026-12-24) publishes the two events (its ADR 0046) and its AsyncAPI is the one pinned here.
  Changed because the producer merged its ADR 0049 (2026-12-26): the pin was refreshed and `PathHeadcountSampled` now
  shares the topic. It is additive and off by default there; the two consumed messages are byte for byte what they were,
  and the consumer names it as deliberately ignored (committed past, nothing stored, no dead letter).
  A producer older than that publishes none: every row of this deployment would then stay pending, and with the group
  set and nothing arriving, become a no show. That is what the group is for: a deployment that has not deployed the
  producer and the chart's group and topic does not set `ATTENDANCE_CONSUMER_GROUP`, and judges no absence (decision 10).
- A row that enters `no_show` and then `late` raised two events; a consumer keeps the highest `version`. That pair is
  accepted: the first is true when it is raised, and the second corrects it.

### What is not built

- The purge of `attendance_records` and of the `attendance` rows of `consumed_events` (row 39 of the packaging record):
  batch `DELETE ... LIMIT` in the housekeeping loop of rows older than the longer of the topic's retention and 90 days.
- The choice between the options for a miss older than the announce age (decision 14): the rule is built, the better
  marker is a row of the packaging record.
- Replay of the dead-letter topic: it is a manual operation (decision 16).
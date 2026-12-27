# ADR 0020: The schedule proposal: a deterministic greedy that proposes and never commits

## Status

Accepted (2026-12-27).

## Context

The coverage (ADR 0014) tells a planner where the roster is short: for each shift and process path, the heads the labour plan
requires against the heads the rosters put there. Closing a gap is still done by hand, one `POST .../assignments` at a time
(ADR 0013), and a planner who fills a week of gaps spends the week finding out which associates the roster would refuse. The
roster knows the answer: it already judges every assignment against the profile, the qualification, the site, time off, the
windows an associate cannot work, double booking and the three work rules (ADR 0012, 0013, 0018).

This ADR adds a read: ask for a proposal for a site and a range of days and get back the assignments that would fill the gaps
and the gaps that could not be filled, each with its reason. It builds on 0013 (the roster and its rules), 0014 (the gaps) and
0018 (time off), and changes no rule of any of them. Software proposes; a human commits (ADR 0001, invariant 3, which said a greedy proposal arrives in a later wave and a solver is a separate decision). A proposal is
the planner's input, never an assignment.

## Decision

### What it is

1. **A proposal is a computation, not a resource.** `POST /sites/{site}/schedule-proposals` takes `from`, `to` (both days
   included) and optionally `paths`, and answers `200` with `proposed` (assignments in the order to apply them, each shaped as
   an assignment: `associate_id`, `scheduled_shift_id`, `intended_path`, plus the day and the window of the shift), `unfilled`
   (each gap that stays open with `missing`, a `reason` of a closed list and, for a broken work rule, the `rule`), `truncated`,
   and the `schedule` it was computed against (its dates, its status and the version it had when it was read).
2. **Nothing is stored and nothing is published.** There is no table, no migration, no outbox row, no event, no unit of work.
   The planner applies what they want through the existing add-assignment call, one call per entry, and publishes as before
   (`TestTheProposalUseCaseStoresNothingAndRaisesNothing`, `TestTheSQLOfTheProposalOnlyReads`). A proposal only adds: it never
   moves or removes an assignment that exists, and for a gap it never proposes more heads than the gap holds.
3. **The gap is the coverage's gap**: for a shift and a path, what the plan requires less the heads on a roster for that path,
   the published ones and the draft ones together. Gaps of cancelled shifts and of another site are not gaps.

### The rules are the roster's, not a copy

4. **The generator asks the roster.** For each gap it takes a candidate and calls the aggregate's own assignment command on a
   private copy of the schedule (`schedule.Restore` from the snapshot, then `Assign`), and keeps the assignment if the roster
   accepts it. The rule functions are the ones `POST .../assignments` runs: there is no second implementation of the home site,
   the qualification and its expiry, time off, the windows an associate cannot work, the double booking in any schedule, the rest
   between shifts, the weekly minutes, the days in a row, or the cap on the assignments of a schedule. A rule added to the
   roster is a rule of the proposal in the same commit.
5. **Each accepted assignment is added to the private copy** before the next gap is looked at, so what the proposal adds counts
   for the rest of it: the minutes, the days in a row and the double booking see it.
6. **The key property**, in `TestPropEveryProposedAssignmentIsAcceptedByTheRosterAndTheGapsLeftAreTheOnesReported`: for random
   states (who works where and holds what, the shifts, the plans, the rules, what is already assigned, time off, windows an
   associate cannot work, a draft or a published roster) every assignment of the proposal is accepted by the roster's
   add-assignment use case, applied in the order given on a copy of the same state, and every gap left is one the proposal
   reports.

### The order, and only the order

7. **Gaps are filled by**: the day of the shift, its start, its id, the path. **Candidates are taken by**: (1) the fewest minutes
   already scheduled in the window (this schedule, the other schedules and what the proposal has added), then (2) the fewest
   assignments already on the day of the shift, then (3) the associate id in byte order. Nothing else orders anything. The
   generator iterates no map, reads no clock but the instant it is given (the injected clock, once per request), and draws no
   random number: the same state and the same request give the same bytes (`TestTheProposalDrawsNoRandomNumberAndTouchesNoEnvironment`).
8. **No performance, adherence, wage or cost is an input** (ADR 0001, invariant 4; ADR 0018, decision 5). The ordering above
   is the whole of the fairness the proposal claims: it spreads hours and does not judge people. The architecture sensor holds
   it in four places: the adherence sensor guards the package like the roster's own (`guardedFromAdherence`), the proposal
   imports only the schedule and the shared kernel, no identifier, string, field tag, SQL text or schema property of the
   proposal in any layer names a wage, a cost, a score, a rate, performance, attendance or adherence
   (`TestNoWageCostScorePerformanceOrAdherenceIsAnInputOfAProposal`), and no migration exists for it.

### Why a greedy now, and a solver port later

9. **The strategy is a port** (`ports.ProposalStrategy`, with `usecases.GreedyStrategy` as the one implementation). A greedy is the
   smallest thing that is right in the way that matters (every line is accepted by the roster), explainable in one paragraph to a
   planner, deterministic, and bounded in work. It is not optimal: it can leave a gap open that another order of choices would
   have closed, and it says so only as far as the reasons it gives. When a solver (constraint programming or MIP) is worth
   its operational weight it replaces the strategy behind the same port and the same contract; the checks of the roster stay
   the judge of what it proposes, so a solver that is wrong is refused by the same function as a greedy that is wrong.
10. **The reasons are a closed list**, each from what the roster said about the qualified associates: `NO_ASSOCIATE_AT_SITE`,
    `NO_QUALIFIED_ASSOCIATE`, `NOT_ENOUGH_QUALIFIED` (all qualified are on the shift and the gap is larger),
    `ALL_QUALIFIED_ON_TIME_OFF`, `ALL_QUALIFIED_UNAVAILABLE`, `ALL_QUALIFIED_BOOKED`, `ALL_QUALIFIED_BREAK_A_WORK_RULE` (with the
    first rule broken: `rest-rule-broken`, `weekly-minutes-exceeded` or `consecutive-days-exceeded`), `ALL_QUALIFIED_BLOCKED`
    (more than one kind of refusal), `SCHEDULE_FULL`, `SHIFT_NOT_SCHEDULABLE` and `SEARCH_LIMIT_REACHED`. An associate counts once,
    by the first rule the roster refuses them for. Adding a reason is additive; a client skips one it does not know.

### Why stateless

11. **A proposal is advice about a moving state, and a stored one would be a second copy of it** that goes wrong the moment an
    assignment, a time off approval or a cancelled shift arrives. Nothing is stored, so there is nothing to invalidate, expire,
    purge, authorise or migrate, and no state in which a half-applied proposal exists. The planner's client holds the answer
    for as long as it likes and the roster judges every assignment again, under its own locks, when it is applied. **A proposal
    can be stale** by then and applying it is still safe: an assignment the world has made impossible is refused by
    `POST .../assignments` with the slug that says why, and an assignment that was made meanwhile is `already-assigned`. The
    answer names the `version` of the schedule it was computed against so a client can tell.
12. **It is a `POST` because its input is a body, and it is safe and idempotent without a key.** It is `x-read-only-post` in the
    contract, takes no `Idempotency-Key` (one that is sent is ignored, never stored, never replayed) and holds none of the
    machinery the writes hold: the guideline's rules for keys do not apply to it, and the linter ruleset says so for this one
    marked operation. Its two refusals that a later request can change (`proposal-window-spans-schedules`,
    `proposal-too-many-gaps`) are RETRYABLE, the others FINAL.

### Bounds

13. **The window is at most 14 days** (`422 proposal-window-too-long`), inside ONE work schedule of the site, `DRAFT` or
    `PUBLISHED` (`404 work-schedule-not-found` when none holds it, `422 proposal-window-spans-schedules` when it leaves the
    one that does), at most 20 `paths`, and at most 500 open (shift, path) gaps (`422 proposal-too-many-gaps`: narrow the
    window or the paths). Over the bound the request is refused and nothing is cut silently.
14. **The work is capped**: at most 1000 candidates (the first 1000 by associate id, read with a `LIMIT`) and 50,000 tries of an
    assignment against the rules. When either stops the proposal early, `truncated` is `true` and the gaps it did not reach
    are `unfilled` with `SEARCH_LIMIT_REACHED`: a truncated answer is still a correct one, it is only not the whole one.
15. **The reads are one bounded set of statements, not one per associate.** The candidates are the ids of the site's profiles that hold a
    path, read in id order with a `LIMIT`, and their profiles, facts and roster rows are then read with `= ANY($1)` over those
    ids; the gaps come off the index of the shift calendar in the order they are wanted in, and the schedules that overlap the
    window in one statement; the number of statements is the same for 20 associates and for 2,000
    (`TestTheStatementsOfAProposalDoNotGrowWithTheNumberOfAssociates`) and no plan reads `work_profiles`, the qualifications, the
    shifts, the coverage or the schedules whole at 50,000 associates, 5,000 shifts and 1,500 schedules
    (`TestTheReadsOfAProposalAreBoundedByIndexesAt50000AssociatesAnd5000Shifts`).
16. **No lock is held across the computation.** The reads run in one `REPEATABLE READ`, `READ ONLY` transaction, so the
    proposal sees one state and cannot write (`TestTheSnapshotOfAProposalSeesOneStateAndCannotWrite`); the transaction ends
    before the generator runs. No advisory lock, no `FOR UPDATE`, no outbox: a proposal cannot block a publication or an
    assignment, and cannot be blocked by one.

### REST only

17. **There is no MCP tool.** The surface of `cmd/mcp` is at its ceiling (ADR 0015) and a tool that returns a list of
    assignments an agent would then apply is the first step of a write path nobody has designed: the write tool of that server
    (`publish_work_schedule`) is the only one and is deliberate. When an intent-level read for the supervisor is decided (a row
    in `docs/before-first-release.md`), it reads the same use case. There is no event either: a proposal changes nothing a
    consumer could need to know, and the assignments it leads to announce themselves as always.
18. **Two refusals are new problem types**, `proposal-window-spans-schedules` and `proposal-too-many-gaps`, besides
    `proposal-window-too-long` and `proposal-too-many-paths`. They are in the OpenAPI document, the catalogue of problems and
    the replay class table; the MCP replay-class test skips the `proposal-` slugs because they have no tool.

### What does not change

19. The roster, the coverage, the time off and the work rules gain no field, no rule and no migration. No existing contract is
    broken (`oasdiff breaking --fail-on ERR` is clean); one operation and four schemas are added. The proposal logs nothing
    of its own; its counters
    `workforce_scheduling.schedule.proposals` (outcome, reason), `...proposed_assignments` and `...unfilled_gaps` carry no id and no value a client typed.

## Consequences

- A planner can ask which associates the roster would take for a week's gaps and apply the answer one call at a time, each call
  judged again by the roster. A planner who disagrees with a choice loses one call, not a stored plan.
- The greedy is not optimal and does not try to be: a gap it leaves open may be closable by a different order. The reason it
  gives tells the planner what stopped it, and the port is where a better strategy goes.
- A proposal costs a bounded number of statements and up to 50,000 in-memory tries. It is cheap to repeat and safe to retry,
  and a client that asks for the whole month does so in windows of 14 days.
- The ordering spreads the minutes of the window and the shifts of the day. It does not know who prefers what, who is slow, or
  who costs more, and it will not be extended to: that is decision 8, and a sensor holds it.
- A proposal read while a publication commits sees the state before or after it, never half: the snapshot is one transaction.
- The ceiling on candidates (the first 1000 by id) is a bias toward low ids when a site has more qualified associates than
  that; `truncated` says so. A fairer cut needs the order of the ranking in the query, and the query is the part that cannot be
  made bigger without a plan that has been measured (a row in `docs/before-first-release.md`).

# ADR 0022: The A2A agent: an inbound adapter over the read use cases, two L1 skills and no write

## Status

Accepted (2026-12-27). It lifts one sentence of ADR 0015 ("this context has no A2A agent yet") and changes nothing else of
it: the MCP server keeps its fourteen tools, its one L3 write and its ceiling.

## Context

The fleet is adopting the Agent2Agent protocol so that one context's agent can **delegate** a goal to another's. Three
transports carry three different things and must not overlap: Kafka and CloudEvents carry facts, MCP carries an agent's
tools, A2A carries the delegation of a goal. The fleet rules `a2a`, `agent-authority` and `no-auth-and-mcp` apply, and the
agents already built (workforce-management ADR 0039, warehouse-planning ADR 0018, wes-work-planning ADR 0046, task-interleaving
ADR 0009, labor-performance ADR 0036, process-path-management ADRs 0039 and 0046) are the shape to copy.

Two things are particular to this context. The one write an agent can make through MCP, `publish_work_schedule`, releases a
roster to the people on it: it is the decision of a person (L3, human-commit), and an unauthenticated endpoint cannot verify a
person. And the facts a delegating agent wants most (the open gaps, who missed a shift, who is away, what is on offer) are
REST reads that have no MCP tool, because ADR 0015 holds its tool surface to a ceiling of 14.

## Decision

### The adapter and the binary

1. **`internal/adapters/inbound/a2a`** is the adapter: the official `a2aproject/a2a-go/v2` SDK at the fleet pin (`v2.9.0`),
   JSON-RPC 2.0 over HTTP, and nothing else. **`cmd/a2a`** is a third independent deployable beside `cmd/api` and `cmd/mcp`
   (port `8093`, `A2A_ADDR`): `GET /healthz`, the Agent Card at `/.well-known/agent-card.json`, the JSON-RPC handler mounted at
   `/` (where the gateway rewrites `/api/a2a/workforce-scheduling` to) and at `/a2a` (the `<CTX>_A2A_ENDPOINT` convention). The
   `Dockerfile` already built every `cmd/*`; it now also exposes `8093` and the chart runs the image with
   `command: ["/app/a2a"]`.
2. **The public URL is configuration, never a default.** `A2A_AGENT_URL` is required, an absolute `http(s)` URL, and refused when
   its host is `localhost`, a loopback or an unspecified address: the card advertises exactly that value, and a card that points
   at a local address misleads every client. A missing or wrong value is a boot error that names the variable, raised before
   telemetry, any connection and the listener.
3. **No authentication**, like the rest of the fleet: the card declares no security scheme, `TestNoAuthMiddlewareReintroduced`
   holds, and a request with or without an `Authorization` header gets the same answer. A level is a label, not a permission.
4. **One composition.** The pool, the embedded migrations and every use case are built by `internal/composition`, as for the
   other two binaries. The agent is handed `composition.Reads`, a value of seven methods (the gets and lists below) that keeps
   nothing else of the use cases, so its adapter cannot name a command.
5. **Message-only, no Task lifecycle.** Every sibling agent is message-only, and both skills are request and response reads, so
   there is no `submitted`, `working` or `canceled` state to track: a call is one message and one reply message that carries the
   caller's `contextId` (and `taskId` when the caller referenced one), and asking the agent for a task answers that there is
   none. A refusal or a failure is **answered in the message** as an RFC 7807 problem, never raised as a JSON-RPC error: a failed
   read is a problem and is never dressed as a completed one (an answer is exactly one of a result and a problem).
6. **No Kafka, no outbox, no consumer, no sweeper.** The agent writes nothing, so it publishes nothing and has no Kafka or
   adherence setting; it makes no REST, MCP or A2A call to a sibling context and holds no A2A client.

### The skills: two, both read, both L1

The fleet rule is curated, goal-shaped skills, at most two per context. Assets Control reports more as `A2A_TOO_MANY_SKILLS`,
and process-path-management folded its four reads into two for that reason (its ADR 0046). The reads this task asked for are five
families, so they are folded by the question a delegating agent asks, not by endpoint:

| Skill | Question | Reads (use cases) | Level |
|---|---|---|---|
| `coverage_status` | Does the roster of this site cover the labour the plan requires, and what is open to fill the gap? | `GetSchedule` (with `from` and `to`), `ListCoverage` (`gap=open`), `ListFlexOffers` (`state=OPEN`); with `flexOfferId`, `GetFlexOffer` | **L1** |
| `attendance_status` | Who missed their shift, and who is away? | `ListAdherence`, `ListTimeOff`; with `timeOffId`, `GetTimeOff` | **L1** |

**Why L1, one level each.** A skill is L2 the day it ranks, recommends or proposes an action (ADR 0015 decision 9). Both skills
return facts: the rows come in the order of their key, `gapHeads` is arithmetic the read model already holds, and `gap=open` and
`state=OPEN` are filters, not a ranking. Neither skill changes state, so neither is L3, and no ADR of this context grants L4.
A skill carries one level, so the first skill that proposes (the schedule proposal, below) will be its own skill and L2.

**Bounds.** Every list is cut at `limit` (1 to 50, 20 when omitted; a limit of 0, a negative one or one above 50 is
`invalid-list-query`) with a `hasMore` flag; the roster of `coverage_status` lists its first 100 assignments and says so when it
cuts (`assignmentsTruncated`, the count is of all of them). The JSON of a request is at most 8 KiB (`payload-too-large`, 413) and
no argument is longer than 128 characters. `from` and `to` come together and name exactly the period of one schedule. An id
argument (`flexOfferId`, `timeOffId`) answers that one record and is given alone, as in process-path-management ADR 0046.

**Not MCP tools.** The skills are not tools, so **the tool ceiling of ADR 0015 (14) is untouched** and `TestToolSurface`,
the registry golden and the fleet snapshot do not move. Two of the families have no MCP tool (adherence, time off requests and
flex offers are REST reads; before-first-release rows 38, 44 and 49 keep the question of an MCP intent-level read open), so
these two skills are a read of REST-only data through the same use cases the REST handlers call. That is a deliberate widening
of what an agent can *read*, asked for by the owner; it widens nothing an agent can *do*.

### What is deliberately not reachable: every write

| Not offered | Why |
|---|---|
| `publish_work_schedule` (the one MCP write, L3) | Publication releases a roster to the people on it and announces `SchedulePublished`, `AssociateScheduled` and `AssociateUnscheduled`: **human-commit**. An unauthenticated endpoint cannot verify a person, and a delegation of a goal is not the decision. The MCP tool keeps its idempotency guard and its attribution; a caller that needs a roster published asks a person, who publishes through REST or the MCP tool with their own envelope. |
| open a schedule, assign, unassign | They build the roster a person will publish. REST only, as in ADR 0015. |
| request, approve, decline, cancel time off | The decision about a person's absence (and an approval is refused while a published assignment overlaps). |
| open, accept, close a flex offer | An acceptance moves an associate on or off a roster; opening and closing change the offer the associates see. |
| work rules, work profiles and qualifications, shift patterns and shifts | Reference data and the calendar, written by people and by the calendar's own consumers. |

The fleet rule says a write skill exists only where the MCP surface already offers that exact write. Only the publication
qualifies here, and it is excluded by decision, not by omission: no bounded L1 or L2 action exists that is safe to take without a
person (an L1 or L2 skill changes nothing, and everything else is L3). The authority skill and the `agent-authority` rule give no
case where a state change is allowed below L3.

### Reading is structural, not a promise

- `Reads` is the seam: seven methods, every one a get or a list. `TestTheReadsSeamHoldsOnlyGetsAndLists` pins the exact set.
- `TestAgentSurfacesAreReadOnly` (the harness template's read-only agent sensor, before-first-release row 14, which applies to
  this surface and not to the MCP server, row 29) fails when the adapter or `cmd/a2a` names a use case, port or Postgres
  identifier that is not on the read allowlist, a write verb of this service (`PublishSchedule`, `AssignAssociate`,
  `ApproveTimeOff`, `AcceptFlexOffer` and the rest of the commands) on any value, a raw driver, Kafka, the outbox, the CloudEvents
  encoder, the REST or MCP adapter, or a `Reads` interface that is not the seven reads.
- `TestA2AAdapterDependencyRule` keeps the adapter to the application and domain layers and keeps everything else from importing
  it; `TestNoOutboundA2AClient` keeps the context a server only.
- `TestNoWriteOrPublishCapabilityIsReachableThroughTheAgent` calls every name a write could go by and every argument one could
  hide in: each is an `unknown-skill` or an `invalid-argument`, the store and the outbox are untouched and no read ran.
- `TestEverySkillReadsThroughTheUseCasesAndOnlyThroughThem` runs every path of both skills over a spy of the reads: each calls
  exactly the read it promises, so the answer is the use case's and not a copy of its persistence.

### Errors

A refusal is an in-band problem with the `type` URI of the REST adapter (`https://errors.workforce-scheduling.warehouse-systems.dev/<slug>`)
and **the status and slug of the REST problem for the same error**: `404 work-schedule-not-found`, `time-off-not-found`,
`flex-offer-not-found`, `422 invalid-site-code`, `invalid-associate-id`, `invalid-qualification-name`, `invalid-local-date`,
`invalid-period`, `invalid-time-off-id`, `invalid-flex-offer-id`, `400 invalid-list-query`. `TestEveryProblemOfTheAgentHasTheTargetAndStatusOfItsRESTTwin`
reads the REST catalogue's source and fails when a status or a slug differs. A database error that may succeed later is
`503 temporarily-unavailable`; anything else is `500 internal-error` with a fixed detail. The agent's own request-shape problems are
`400 malformed-skill-request`, `unknown-skill` and `invalid-argument`, and `413 payload-too-large`. The text of an answer is
this adapter's, never the message of an error. Input is strict: an unknown argument and trailing data are refused, never ignored.

### Telemetry (ADR 0017)

Each call runs in a span `a2a.skill <id>` with `a2a.skill`, `warehouse.authority`, `gen_ai.operation.name=invoke_agent` and
`gen_ai.agent.name`; a skill id the caller invented, or a malformed call, is `a2a.skill unknown`, because the id is the
caller's text. A refusal marks the span with the slug of its problem. **No associate id, shift id or database text reaches a
span, an event or a log line**: an unexpected error is logged by its SQLSTATE or, for anything else, by its Go type alone
(the text of an error quotes an associate id or a row, and a request-derived line break forges a log line). The HTTP chain is
the one of `cmd/mcp` (request id, otelchi span and RED histogram, request log, recover; `/healthz` is left out).

### The gateway

The owner's split applies: **REST goes through Kong; MCP and A2A go through the Agent Router (Envoy)**. The public path is
`/api/a2a/workforce-scheduling`, rewritten to `/`, so the card stays at `/api/a2a/workforce-scheduling/.well-known/agent-card.json`
(warehouse-infra ADR 0014). The fleet rule file `a2a.md` still says Kong for the route; ADR 0014 of warehouse-infra supersedes
that sentence for the A2A routes and the rule file is to be corrected by its owner (the suggested text is in the report of
this change). There is no chart in this repository yet: the route, the value that renders `A2A_AGENT_URL` and the chart tests are
before-first-release rows 61 to 63.

## Consequences

- A delegating agent can ask what a planner asks before a shift (is the roster covered, what is on offer, who is missing, who is
  away) with one message each, and gets a structured answer and a one-line summary, or a problem it can branch on. It cannot
  change a roster, release one, decide an absence or answer an offer, so what a wrong delegation can cost is bounded to a read.
- `cmd/a2a` boots through `composition.OpenPool`, which runs the embedded migrations (as `cmd/mcp` does; golang-migrate's
  advisory lock makes concurrent starts safe), so the role in its `DATABASE_URL` still holds DDL rights. A read-only agent
  that holds no write grant needs a migrations DSN split from the runtime DSN: before-first-release row 67.
- The skills read the local copies of other contexts' facts (the labour plan, the attendance facts) through this context's
  tables only; the agent makes no call to any sibling.
- **The schedule proposal (ADR 0020, `GET /sites/{site}/schedule-proposals`) is deliberately not a skill, and the decision is
  taken here, not deferred.** It is on `develop` and could be called through `Reads`; the fleet rules say why it is not:
  - It is **L2**: it ranks and proposes assignments. `agent-authority` gives a skill exactly one level, so it cannot join
    `coverage_status` or `attendance_status` without turning a fact skill into a recommendation (the authority skill: a read skill that can return a
    recommendation is L2, not L1). It would be a **third skill**, and `a2a` allows at most two per context (Assets Control reports
    `A2A_TOO_MANY_SKILLS`); no sibling goes past two, and none was granted an exception.
  - The rules allow an L2 skill in principle (read-only, changes nothing), so this is not an authority objection. The objection is the one ADR
    0020 decision 17 gives for MCP: a list of assignments an agent would then apply is the first step of a write path nobody has
    designed, and in this context the apply step is `POST .../assignments` followed by the publication, both human-commit.
    Which agent may delegate "propose and then apply" is the supervisor's decision (before-first-release row 53), not this
    adapter's.
  - Cost: a proposal reads up to 5,000 qualified associates and asks the availability port once per associate tried (ADR 0020,
    decisions 18 and 19), on an unauthenticated endpoint with no rate limit (not in this change). Two cheap reads are not
    the place to carry it.
  What would reopen it: the row 53 decision names the A2A agent as a caller, and either the two-skill rule yields in writing for
  an L2 `propose_assignments` skill (its own level, its own card entry, `Reads` gains one method and the read-only sensor's allowlist
  one name in the same reviewed diff) or the proposal is folded into an MCP intent-level read. Before-first-release row 64 records it.
- Any change to the card also changes the fleet card index (warehouse-docs `a2a-cards.py --add-built`, the A2A agents page and
  the capability graph); the supervisor's pin of that graph follows. The card is pinned here by
  `internal/adapters/inbound/a2a/testdata/agent_card.golden.json`, regenerated with `-update`.
- Not in this change: a Task lifecycle, an A2A client, streaming, push notifications, an `agents.colocate` pod (row 13 applies when
  the chart exists), rate limiting and a per-call audit record.

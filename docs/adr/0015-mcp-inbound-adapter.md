# ADR 0015: The MCP server: an inbound adapter over the use cases, thirteen reads and one L3 write

## Status

Accepted (2026-12-24).

## Context

The REST API (ADR 0008) is the contract of this service for code its owners write. An agent, a model that chooses which
call to make and with which arguments, needs the same facts and one action: publish a roster a person approved. This ADR
gives the context an MCP server beside the REST API. It follows the fleet rules `no-auth-and-mcp` and `agent-authority`
and the shape of the servers of workforce-management and yard-management, and it changes none of ADRs 0001 to 0014. The
domain and the application layer learn nothing of MCP, with one exception stated under "Attribution".

This context has **no A2A agent yet**. Nothing here declares agent skills, and no skill, card or `a2a` binary exists. The
fleet rule `a2a` applies the day one is built; its authority levels and tags will then follow the levels below.

## Decision

### The adapter and the binary

1. **`internal/adapters/inbound/mcp`** is the adapter: the official MCP Go SDK (`modelcontextprotocol/go-sdk`, the version
   the fleet pins in workforce-management), Streamable HTTP only, `Stateless: true`. Stateless means no `Mcp-Session-Id` is
   issued, so the server answers the 2026-07-28 revision's per-request `server/discover` handshake and still answers a
   legacy `initialize`. Nothing here depends on state between calls: the one write carries its own key. stdio is not built.
2. **It calls the use cases and nothing else.** A tool maps its arguments to the same command or query value the REST
   handler builds, calls the same use case and maps the answer to a struct of its own (the REST body, field for field). No
   MCP-only code path reads or writes anything. `TestMCPAdapterDependencyRule` (`internal/architecture`) keeps the adapter
   to the application and domain layers and keeps everything else from importing it.
3. **`cmd/mcp`** is a second, independent deployable (port `8090`, `MCP_ADDR`): `GET /healthz` unauthenticated, the handler
   mounted at `/` and `/mcp`, the same OTel and RED instrumentation as `cmd/api` (the probe is left out of both). It runs on
   Postgres only, like `cmd/api`: a missing `DATABASE_URL` is a boot error that names it, before telemetry, any connection
   and the listener. The `Dockerfile` already built every `cmd/*`; it now also exposes `8090` and the chart runs the image
   with `command: ["/app/mcp"]`.
4. **One composition.** The pool, the embedded migrations and every use case are built by `internal/composition`, which
   `cmd/api` and `cmd/mcp` both call, so a command raised through either surface runs the same rules and commits its
   events to the same outbox the same way. `cmd/api`'s wiring moved there with its behaviour and its tests unchanged.
5. **Who relays.** `cmd/mcp` writes outbox rows and never publishes: it runs no relay and holds no Kafka setting
   (`KAFKA_BROKERS` is not read). The relay `cmd/api` runs drains the rows both binaries write, which keeps the one relay,
   the one attempt cap and the one set of outbox alerts. The cost is that a publication through MCP reaches the topic only
   while a `cmd/api` pod runs; the rows wait in Postgres otherwise (ADR 0009 already makes that the contract of an
   outage). An integration test boots `cmd/mcp`, publishes, finds the rows unpublished, starts the relay on a real broker
   and reads the stamped event from the topic.
6. **No authentication**, like the rest of the fleet (`no-auth-and-mcp`): every route is open at this layer and the access
   control is the network boundary of the cluster. A tool's level is a label, not a permission.

### The tools

7. **Thirteen reads, all L1**, read-only, idempotent and closed-world, each over the use case of the REST read with the
   same filters, the same keyset cursor (a cursor from REST pages here and the other way round) and the same limit cap
   (`limit` 1 to 500, 100 when omitted; over the cap is `invalid-list-query`):
   `get_scheduled_shift`, `list_scheduled_shifts`, `list_shift_patterns`, `get_shift_pattern`, `get_work_profile`,
   `list_work_profiles`, `get_work_rules`, `list_work_rules`, `get_work_schedule`, `list_work_schedules`, `get_coverage`,
   `list_coverage` and `list_unmatched_plans`. A list answers `{items, nextCursor}`.
8. **Exactly one write, `publish_work_schedule` (L3)**: `site`, `from`, `to`, `idempotency_key` (required) and the optional
   `initiated_by`. It calls the use case behind `POST /sites/{site}/work-schedules/{from}/{to}/publications`, so a roster
   that breaks a rule is refused whole with the violations and nothing changes (ADR 0013). `readOnlyHint` false,
   `destructiveHint` false (a publication adds a fact and removes none), `idempotentHint` true. There is no tool to assign,
   unassign, open, define rules or write a profile: the roster is built through the REST API and the tool publishes what a
   person approved. `TestToolSurface` lists the tools over the real handler and fails on a get or list that is not
   read-only and on any other verb.
9. **The level of a read.** A fact in a sort order is L1: `list_coverage` returns rows in the byte order of their key and a
   flag, `gap_heads`, that is arithmetic (`max(0, required - published)`); `gap=open` is a filter, not a ranking. A tool moves
   to **L2 the day it ranks, recommends or proposes an action** (a "most urgent gaps first" tool, a suggested assignment): that
   tool, and only that tool, is declared L2 and the L2 constant is added then (none exists now, because `unused` rejects a
   constant nothing references). L3 is a tool that changes state. L4 is granted by no ADR of this context, so none exists.
10. **Tool count.** The charter of the fleet says a server should expose at most eight tools unless the PR justifies more. Here
    the thirteen reads are one per read model of the REST API (calendar, profile, rules, schedule, coverage), a `get` and a
    `list` each, and none is a bulk dump: every list is paged. Merging a get into its list would make a model send an empty
    filter to read one row. The ceiling is **14** and `TestToolSurface` pins the exact set; raising it is an amendment of this
    ADR.
11. **A resource and a prompt, because each maps to a read.** `coverage://{scheduled_shift_id}/{path_id}` answers what
    `get_coverage` answers (same use case, JSON); there is no resource without a tool behind it. The prompt
    `review_roster_before_publishing` is a standard procedure that reads no data: read the roster, the rules and the open
    gaps, put them to a human, publish with a unique key and `initiated_by`, report the violations of a refusal and stop. No
    other resource or prompt exists.

### Errors, idempotency and replay

12. **A refusal is a tool result with `isError` true**, never a transport failure, with the text `<slug>: <detail>` and the
    structured `{slug, detail, retryable, violations, violation_count}`. The slug is the one of the REST problem for the same
    error (`errorCatalogue`, one table: the slug, the HTTP status the REST adapter answers and the replay class). The
    violations of a refused publication are listed (at most 100, `schedule.MaxListedViolations`) with the count of all of
    them. A database error that is not the data's is `temporarily-unavailable` (retryable); anything else is
    `internal-error` with no cause in the answer, logged with its line breaks removed. A test reads the REST catalogue's
    source and fails when a slug, a status or a replay class differs between the two surfaces.
13. **`idempotency_key` is required**, 1 to 128 printable ASCII characters (the REST rule), and the write runs through the
    same store and unit of work as the REST `Idempotency-Key`: the schedule, its events and the stored answer commit or roll
    back together. The stored key is `mcp:` plus the SHA-256 of the tool name and the key, so the two surfaces never share a
    row and one purge serves both. The fingerprint is the tool and its business arguments (`site`, `from`, `to`), without the
    key and without the attribution: the same publication retried by another agent id replays. The same key with other
    arguments is `idempotency-key-reused` (REST's 422).
14. **The replay classes are REST's** (`docs/idempotency-replay-classes.md`): a success is stored and a replay answers it, marked
    `_meta` `com.warehouse/idempotency-replayed`; a FINAL refusal (`schedule-already-published`, a value problem) is stored
    with its REST status and replays; a RETRYABLE one (`schedule-not-publishable`, a state that can change) and any
    unclassified error roll everything back and store nothing, so the same key retries the work. Racing identical calls run
    the work once: the primary key keeps the first writer, the losers roll back and replay its answer.

### Attribution

15. **`shared.Initiator`** (`agent`, `via`; the zero value is none) is stamped by a new entry point, `PublishScheduleInitiatedBy`;
    `PublishSchedule` (REST and every existing caller) is unchanged and stamps nothing. The aggregate puts it on
    `SchedulePublished`, and the event's data gains an optional `initiated_by {agent, via}` that is omitted when none. `via` is
    set by the adapter (`mcp`), never by the caller; the agent id is a free label of 1 to 128 characters that grants nothing.
    This is an additive change of the AsyncAPI v1 message (`asyncapi_breaking.py` against the base reports no breaking
    change). It is the only domain or application change this ADR makes.

### Governance and telemetry

16. Every tool declares `_meta` `com.warehouse/authority`. `TestEveryAgentToolDeclaresAuthority` lists the tools over the real
    Streamable HTTP handler with every optional port wired and requires one valid level per tool, L1 or L2 for a read-only
    tool and L3 for the rest; the registry, with its input and output schemas, is pinned byte for byte by
    `testdata/tool_registry.golden.json` (`-update` regenerates it). Every argument is described and says "optional" when it
    is, and a tool refuses an argument it does not declare. Tool names are checked against the fleet snapshot
    (`testdata/fleet_tool_snapshot.golden`, the union of the siblings' copies and this server's fourteen names).
17. Each call runs in a span `mcp.tool <name>` with `warehouse.authority`, `mcp.tool.name` and
    `gen_ai.operation.name=execute_tool`; a refusal marks the span with the slug (a bounded value) and never with free text.

## Consequences

- An agent can read what a planner reads and publish an approved roster, attributably and at most once per key. It cannot
  change a roster, so a wrong publication is bounded to what a person approved.
- The relay lives in `cmd/api` alone. A deployment that runs `cmd/mcp` without `cmd/api` writes events nobody publishes; the
  outbox alerts of ADR 0009 are the signal.
- The tool surface is a contract: a new tool changes the golden, the fleet snapshot of every sibling and this ADR.
- No A2A agent exists. When one does, its skills read through the same use cases and carry the levels above.

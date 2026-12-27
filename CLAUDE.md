# CLAUDE.md — workforce-scheduling

`workforce-scheduling` is a bounded context of the `warehouse-systems` fleet (GitHub org `IQVO`, Go module
github.com/claudioed/workforce-scheduling, scaffolded from warehouse-harness-template). Classification: **Generic** subdomain, WMS tier (ADR 0001). It answers one question: which
associates are scheduled on which dated shift, within the site's work rules and their qualifications and
availability, and does that schedule cover the labour the plan requires. It does NOT own the labour requirement
(warehouse-planning), path assignment during a shift (workforce-management), standards and performance
(labor-performance), task dispatch (fulfillment-execution), or payroll, timecards, hiring and HR records (out
of the fleet). Richest aggregate: `WorkSchedule` (package `schedule`). The domain packages built so far are `shared` (value types), `calendar` (`ShiftPattern`, `ScheduledShift`; ADR 0005), `profile` (`WorkProfile` and its qualification registry; ADR 0010), `rules` (`WorkRulePolicy`, the work rules of a site; ADR 0012), `schedule` (`WorkSchedule`, the roster of a site: assignments, publication, late changes; ADR 0013), `coverage` (ADR 0014: not an aggregate but a projection beside the schedule, the heads a labour plan of warehouse-planning requires against the heads of the published rosters, per scheduled shift and path), `adherence` (ADR 0016: a second projection beside the schedule, whether the associate of a published roster came on time, late, not at all or left early, judged from workforce-management's attendance facts and the clock; it is a report and never an input of the schedule), `timeoff` (ADR 0018: the `TimeOffRequest` aggregate, an associate's request to be away; an approved window blocks the roster at assignment and at publication, and only an approval is announced, as `TimeOffApproved`) and `flex` (ADR 0019: the `FlexOffer` aggregate, a VET over a coverage gap or a VTO over a surplus; an acceptance goes through the use cases of the roster and its rules, an offer is closed in the unit of work of the change that takes its ground or moves its shift, and its opening, each head and its end are announced as `FlexOfferOpened`, `FlexOfferAccepted` and `FlexOfferClosed`). Binaries under cmd/: api (REST, the outbox relay, the labour plan and attendance consumers, the adherence sweeper) and mcp (the MCP server over the same use cases, ADR 0015); both are wired by internal/composition.

## Hard rules (each one cost an incident or is fitness-tested)

1. **Hexagonal dependency rule.** The domain layer (internal/domain) depends on nothing internal but domain;
   the application layer only on domain and application; inbound and outbound adapters never depend on each
   other; only cmd/ and internal/composition (the pool and the use cases both binaries share; `TestOnlyCmdImportsTheComposition` keeps every other layer from importing it) wire layers. No JSON tags, SQL or HTTP types in the domain. `make arch-test` enforces it
   (`internal/architecture/architecture_test.go`).
2. **Real infrastructure at runtime.** A cmd/ binary and internal/composition never import the in-memory adapters (test doubles only;
   the fleet runs on real Postgres and Kafka): `TestRuntimeBinaryHasNoInMemoryAdapters` (it scans both; `TestCompositionHasNoInMemoryAdapters` names the composition alone). No `.go` file at the
   module root (`TestNoGoFilesAtRepoRoot`); the godog runner lives in features/.
3. **No auth layer on REST or MCP** (fleet-wide revert 2026-09-11): never add bearer/JWT/API-key middleware
   (`TestNoAuthMiddlewareReintroduced`). Agent authority is declared per MCP tool / A2A skill instead
   (`.claude/rules/fleet/agent-authority.md`).
4. **No outbound calls to sibling contexts without an ADR.** Cross-context data arrives as events kept in
   local copies (`.claude/rules/fleet/context-boundaries.md`).
5. **An ADR comes first** for a new cross-context contract or any auth. Repo-specific rules (ADR 0001): associates are opaque ids, no names, contact or pay fields,
   reasons are codes never free text; no individual performance score is a scheduling input; a coverage gap is
   a flag, never a decision; `scheduled_shift_id` is minted only here (ADR 0002).
6. **Events: CloudEvents 1.0 is MANDATORY** on every Kafka message produced or consumed (structured mode,
   no flat envelope, no dual-write, no dual-read, no envelope toggle; `TestNoEventEnvelopeToggleOrFlatEnvelope`).
   Build and decode ONLY through the generated CloudEvents helper package (internal/adapters/kafka/cloudevents); `type` is
   `com.warehouse.wms.workforce-scheduling.<entity>.<EventName>`, with `source` and
   `dataschema` exactly as that helper builds them. A breaking payload change is a new `.v2` type, never a
   mutation. Consumers dispatch on the FULL `type`, dedupe on `id`, and skip/DLQ (never crash on) anything
   that fails validation. Full rule: `.claude/rules/integration-events.md`.
7. **Events leave through the transactional outbox only**: the aggregate save and the encoded CloudEvents
   commit in one transaction; a relay publishes. Never write to Kafka from a handler or a use case.

<!-- harness:system-assets:start (generated by tools/migrate_v4.py in warehouse-harness-template; do not hand-edit) -->
## System assets: every contract change produces a new asset

A change to a REST API, an event (channel, type, payload), an MCP tool, an A2A skill, or a call this context makes or an event it consumes is only done when the release that carries it has its folder `system/<version>/` on develop. Order: merge the change, release, deploy, then build the folder with the `system-assets-release` skill and PR it. Update `system/interactions.overlay.yaml` in the SAME PR as the integration change. The fleet `harness-health` report flags a release without its folder.
<!-- harness:system-assets:end -->

## Commands

```bash
make check-fast   # fmt-check + vet + arch-test: run before saying "done"
make check        # fmt-check vet build lint test
make check-all    # check + coverage + arch-test + bdd (the full local gate)
make integration  # real Postgres/Kafka via testcontainers (needs Docker)
make mutation     # gremlins on the richest aggregate (thresholds in .gremlins.yaml, measured first)
make guide-lint   # these guides: skills load, references resolve, context budget
make harness-test # unit-test the agent hooks
```

`cmd/api` serves the REST API (`apis/openapi.yaml`) over Postgres, the only runtime (no in-memory mode). Environment: `DATABASE_URL` (required), `MIGRATIONS_DATABASE_URL` (a direct DSN for the boot migrations; default `DATABASE_URL`), `HTTP_ADDR` (default `:8080`), `SHUTDOWN_DRAIN_DELAY` (default `5s`: the wait between `/readyz` flipping to 503 and the HTTP drain), `IDEMPOTENCY_PURGE_INTERVAL` (default `1h`, up to `24h`: how often expired idempotency answers and old published outbox rows are purged; the loops stop before the pool closes), `KAFKA_BROKERS` (required, comma-separated: the brokers the outbox relay publishes to and the two consumers read from), `OUTBOX_RELAY_INTERVAL` (default `500ms`, up to `1m`), `OUTBOX_BATCH_SIZE` (default `100`, 1 to 1000), `OUTBOX_MAX_ATTEMPTS` (default `20`, `0` = unlimited: failed sends before a row is no longer claimed), `OUTBOX_RETENTION` (default `168h`, up to `8760h`: how long a published outbox row is kept), `LABOUR_PLAN_CONSUMER_GROUP` (unset by default and then the consumer is off: the consumer group of the consumer of warehouse-planning's `LabourPlanCommitted` on `warehouse.warehouse-planning.events`, which keeps the local plan copy and feeds the coverage; a message that breaks the contract goes to `warehouse.warehouse-planning.events.dlq`, a failure of the environment is retried and never dead-lettered, and a consumer that stops makes the process exit so the pod restarts; ADR 0014), `ATTENDANCE_CONSUMER_GROUP` (unset by default and then the consumer is off: the group of the consumer of workforce-management's `AssociateShiftStarted` and `AssociateShiftEnded` on `warehouse.workforce.events`, which keeps the attendance copy and feeds the adherence; a message that breaks the contract goes to `warehouse.workforce.events.dlq`, a failure of the environment is retried and never dead-lettered, and a consumer that stops makes the process exit; it is also the switch of the judgement: with it unset no absence is judged and the sweeper is not built, and `cmd/mcp` reads it only for that, starting no consumer; ADR 0016), `ATTENDANCE_SWEEP_INTERVAL` (default `1m`, `0` = off, otherwise `1s` to `24h`: how often the sweeper judges the no shows nothing arrived for), `ATTENDANCE_LATE_GRACE` (default `10m`), `ATTENDANCE_NO_SHOW_AFTER` (default `60m`) and `ATTENDANCE_EARLY_LEAVE_TOLERANCE` (default `10m`), each a Go duration from 0 to 8h (the no show limit above 0 and not below the grace), also read by `cmd/mcp`, `LOG_LEVEL` (default `info`), `OTEL_SERVICE_NAME` (default `workforce-scheduling`), `OTEL_EXPORTER_OTLP_ENDPOINT` (default `localhost:4317`), `SERVICE_VERSION` and `ENVIRONMENT`. A missing `DATABASE_URL` or `KAFKA_BROKERS` is a boot error naming it, raised before the listener binds. The domain events a command raises are CloudEvents rows of the transactional outbox, written in the same transaction as the aggregate and published by the relay `cmd/api` runs (ADR 0009); `/readyz` looks at Postgres only. The two consumers and the sweeper stop before the relay on shutdown (they write to the outbox), and the relay before the pool closes.

`cmd/mcp` serves the MCP surface (`internal/adapters/inbound/mcp`, ADR 0015) over stateless Streamable HTTP on :8090 (`/` and `/mcp`, `GET /healthz`, liveness only), unauthenticated, on Postgres only: thirteen L1 read tools (a deliberate one-to-one mirror of the REST reads, to be replaced or trimmed before the first release) and one L3 write, `publish_work_schedule`, with a required `idempotency_key` and an optional `initiated_by`; a success means committed and queued in the outbox. It runs no relay: the relay of `cmd/api` drains the outbox rows it writes, and the outbox gauges exist only in `cmd/api`, so `cmd/mcp` is never deployed without `cmd/api`. Environment: `DATABASE_URL` (required), `MIGRATIONS_DATABASE_URL` (default `DATABASE_URL`), `MCP_ADDR` (default `:8090`), `ATTENDANCE_CONSUMER_GROUP` (read only to know whether the floor is collected; it must equal the value `cmd/api` runs with, and no consumer starts here), `ATTENDANCE_LATE_GRACE`, `ATTENDANCE_NO_SHOW_AFTER` and `ATTENDANCE_EARLY_LEAVE_TOLERANCE` (as in `cmd/api`), `LOG_LEVEL`, `OTEL_SERVICE_NAME` (default `workforce-scheduling-mcp`), `OTEL_EXPORTER_OTLP_ENDPOINT`, `SERVICE_VERSION` and `ENVIRONMENT`; no `KAFKA_BROKERS`. A missing `DATABASE_URL` is a boot error naming it, raised before the listener binds.

## Where things are written down (read before editing the matching area)

- `.claude/rules/domain-model.md`: ubiquitous language, aggregates, events, use cases.
  `.claude/rules/rest-api.md`: endpoints and error slugs.
  `.claude/rules/integration-events.md`: published/consumed events and the CloudEvents rule.
- `.claude/rules/fleet/`: fleet-wide rules copied from the harness template; never edit them here
  (their canonical copies live in warehouse-docs, agents/fleet).
- `HARNESS.md`: what each sensor runs and why. `INCIDENTS.md`: the fleet incident log (template-managed,
  byte-identical in every repo; add a row in warehouse-harness-template first).
  `.claude/memory/MEMORY.md`: this repo's own durable heuristics.
- `docs/before-first-release.md`: packaging checklist to finish before the first develop -> main release.
  ADRs live in docs/adr (indexed in README.md); read the one that governs the area before editing it (ADR 0010: the work profile and qualifications; ADR 0012: the work rules of a site and how they narrow the calendar; ADR 0013: the work schedule, its facts, events, exclusion constraints and locks; ADR 0014: the coverage and the labour plan copy, the consumer of warehouse-planning's LabourPlanCommitted; ADR 0015: the MCP server, its one write, who relays, the idempotency and replay rules and the attribution on SchedulePublished; ADR 0016: the adherence and the attendance copy, the consumer of workforce-management's AssociateShiftStarted and AssociateShiftEnded; ADR 0018: time off requests, the rule they add to the roster, the lock order between an approval and an assignment, and TimeOffApproved; ADR 0019: flex offers, the VET and VTO over the coverage, how an acceptance reuses the rules of the roster, the closing of an offer in the unit of work of the change that takes its ground, the offer row as the last lock rank and the shift row as the first, and the events FlexOfferOpened, FlexOfferAccepted, FlexOfferClosed).

harness-template: v4

<!-- harness:scoped-rules:start (generated by tools/migrate_v3.py in warehouse-harness-template; do not hand-edit) -->
## Scoped rules and harness

Claude Code loads each rule below automatically when you touch the matching paths. OpenCode and Codex do NOT: read the rule BEFORE editing matching files.

| When touching | Read |
|---|---|
| `internal/adapters/**/kafka/**`, `internal/adapters/outbound/events/**`, `apis/asyncapi*` | `.claude/rules/integration-events.md` |
| `internal/adapters/inbound/http/**`, `apis/openapi*.yaml`, `apis/openapi/**` | `.claude/rules/rest-api.md` |

Hooks (`scripts/harness/hook.py`, wired for Claude Code, Codex and OpenCode) block pushes to develop/main, `--no-verify`, bare `rm -rf`, and edits to generated files, and feed gofmt/vet findings back after each edit. Before saying "done" run `make check-fast`; the full gate is `make check-all`. Write the failing test first and watch it fail; changing an existing assertion, or lowering a gate threshold, needs a `changed because: <reason>` comment in the same file (the Stop gate runs `scripts/harness/diff_guard.py`). `HARNESS_OFF=1` disables the hooks when debugging the harness itself.
<!-- harness:scoped-rules:end -->

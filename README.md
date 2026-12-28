# workforce-scheduling

`workforce-scheduling` is a bounded context of the warehouse-systems fleet (Generic subdomain, WMS tier). It
decides and publishes which associates are scheduled on which dated shift, within the site's work rules and each
associate's qualifications and availability, and shows whether that schedule covers the labour the plan
requires. It owns shift patterns and the dated shift calendar, the associate work profile, time off, work rules,
the work schedule, coverage, voluntary extra and short time offers, and schedule adherence. It does not own the
labour requirement (warehouse-planning), path assignment during a shift (workforce-management), standards and
performance (labor-performance), task dispatch (fulfillment-execution), or payroll, timecards, hiring and HR
records.

Status: the shift calendar (shift patterns and scheduled shifts) is built end to end: domain, application layer,
Postgres, the REST API and the events it publishes (`apis/asyncapi.yaml`) through a transactional outbox and a Kafka
relay, all served by `cmd/api`. The associate work profile and its qualification registry (ADR 0010) are built the same
way and served by `cmd/api` too: its Postgres adapter (the `C` collation on the ids, pinned by a test, and the
repository contract run on a real database), its REST resources (`/work-profiles`) and the two qualification events
(ADR 0011). The work rule policy of a site (ADR 0012) and the **work schedule**, the roster of a site for up to 42 days
(ADR 0013), are built the same way: the roster is drafted in private, published all or nothing, amended in the open, stored
in Postgres behind two exclusion constraints (`btree_gist`), served under `/sites/{site}/work-schedules` and announced as
`SchedulePublished`, `AssociateScheduled` and `AssociateUnscheduled`. The **coverage** (ADR 0014) is the first thing this service reads from another: it keeps a version-guarded local copy of warehouse-planning's `LabourPlanCommitted` (on its own consumer group, `LABOUR_PLAN_CONSUMER_GROUP`, off unless set), sets the heads a plan requires against the heads of the published rosters per shift and path, serves it under `/coverage` and announces a change of the gap as `CoverageGapDetected`. The **adherence** (ADR 0016) is the second: it keeps a local copy of workforce-management's `AssociateShiftStarted` and `AssociateShiftEnded` (consumer group `ATTENDANCE_CONSUMER_GROUP`, off unless set: without it no absence is judged and the sweeper does not run), judges every assignment of a published roster as on time, late, no show or early leave (a sweeper judges the no shows, `ATTENDANCE_SWEEP_INTERVAL`), serves it under `/adherence` and announces a late start or a no show once as `ScheduleAdherenceMissed`; it is a report and never an input of the schedule. The **time off requests** (ADR 0018) are an aggregate of their own: an associate asks to be away for a window (dates in a zone or two instants, a reason that is a code and never free text), a planner approves, declines or cancels it (`/time-off-requests`), an approved window keeps the associate off every roster, at assignment and at publication, and an approval over a published assignment is refused until the planner takes the assignment off; only an approval is announced, as `TimeOffApproved`. The **flex offers** (ADR 0019) turn the coverage into action: a site offers extra heads over an open gap (VET) or time off over a surplus (VTO), an associate accepts through the same rules as a hand assignment (`/flex-offers`), an offer is closed in the unit of work of any change that takes its ground, and its opening, each head and its end are announced as `FlexOfferOpened`, `FlexOfferAccepted` and `FlexOfferClosed`. The **schedule proposal** (ADR 0020) is a read: `POST /sites/{site}/schedule-proposals` answers which associates a deterministic greedy would put on the open gaps of the coverage in a window of at most 14 days, and the gaps it could not fill with a reason; it asks the roster's own rules for every assignment it proposes, stores nothing, announces nothing and holds no lock, and the planner applies it through the add-assignment call. The **MCP server** (ADR 0015, `cmd/mcp`) gives an agent the same facts through thirteen read tools and one write, `publish_work_schedule` (L3, idempotent, attributable through `initiated_by`); it is unauthenticated like the REST API and has no A2A counterpart yet. The **KPI data product** (ADR 0021) is two more binaries of the same image over an analytical database of its own: `cmd/scheduling-projector` folds this service's own topic into disposable projection tables (the only writer, one transaction per event, highest version wins, no associate stored) and `cmd/scheduling-reports` serves `apis/openapi-reports.yaml`, read-only, with the five workforce KPIs as aggregates (coverage, stability, adherence, VET fill rate and VTO uptake; the overtime share is declared not available and names the missing field). The **A2A agent** (ADR 0022, `cmd/a2a`) answers what a planner asks before a shift (is the roster covered, what is on offer, who missed a shift, who is away) through two read-only L1 skills, `coverage_status` and `attendance_status`, and reaches no write: publishing a schedule stays a decision of a person. No chart exists yet.

## Running the API

`cmd/api` runs on Postgres only and applies the embedded migrations at boot. The API is `apis/openapi.yaml`
(lint it with `make api-lint`).

| Variable | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | none, required | Postgres DSN; a missing value is a boot error, before the listener binds |
| `MIGRATIONS_DATABASE_URL` | `DATABASE_URL` | direct DSN the boot migrations run against (DDL needs a session connection behind a pooler) |
| `HTTP_ADDR` | `:8080` | listen address |
| `SHUTDOWN_DRAIN_DELAY` | `5s` | wait between `/readyz` flipping to 503 and the HTTP drain (`0s` to `5m`) |
| `IDEMPOTENCY_PURGE_INTERVAL` | `1h` | how often answers older than the 24 hour idempotency window plus five minutes are deleted, and published outbox rows older than `OUTBOX_RETENTION`, in batches of 500 (above `0s`, up to `24h`) |
| `KAFKA_BROKERS` | none, required | comma-separated brokers the outbox relay publishes to; a missing value is a boot error naming it |
| `OUTBOX_RELAY_INTERVAL` | `500ms` | wait between relay passes that found nothing (above `0s`, up to `1m`); failed passes back off up to 30 seconds |
| `OUTBOX_BATCH_SIZE` | `100` | rows one relay pass claims (1 to 1000) |
| `OUTBOX_MAX_ATTEMPTS` | `20` | failed sends after which a row is parked: no longer claimed and logged at ERROR (a row the broker refuses for good is parked at once); `0` means unlimited. An operator re-arms a row with `UPDATE outbox_events SET attempts = 0 WHERE id = ...` |
| `OUTBOX_RETENTION` | `168h` | how long a published outbox row is kept before the purge deletes it (above `0s`, up to `8760h`) |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`; logs are JSON and never carry a request body |
| `OTEL_SERVICE_NAME` | `workforce-scheduling` | `service.name` of spans and metrics |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `localhost:4317` | OTLP/gRPC Collector, `host:port` or URL; an unreachable Collector never blocks the service |
| `SERVICE_VERSION` | `dev` | `service.version` of spans and metrics |
| `ENVIRONMENT` | `local` | `deployment.environment.name` of spans and metrics |

`GET /healthz` is liveness, `GET /readyz` the drain gate plus a Postgres ping (Kafka is not part of readiness: the
outbox keeps the events while the broker is away), `GET /metrics` the Prometheus metrics, among them
`workforce_scheduling_outbox_pending`, `workforce_scheduling_outbox_parked` (unpublished rows at the attempt cap),
`workforce_scheduling_outbox_oldest_unpublished_age_seconds` and the published, failed and purged counters. Every `POST` and `PUT` needs an `Idempotency-Key`.

## Running the MCP server

`cmd/mcp` is a second binary of the same image (`/app/mcp`), on Postgres only. It serves MCP over stateless Streamable HTTP at
`/` and `/mcp` and `GET /healthz`; [the tools](docs/mcp/tools.md) and [the governance rules](docs/mcp/governance-charter.md) are
under `docs/mcp/`. It writes outbox rows and publishes nothing: the relay of `cmd/api` drains them, so it has no Kafka setting.

| Variable | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | none, required | Postgres DSN; a missing value is a boot error, before the listener binds |
| `MIGRATIONS_DATABASE_URL` | `DATABASE_URL` | direct DSN the boot migrations run against |
| `MCP_ADDR` | `:8090` | listen address |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `OTEL_SERVICE_NAME` | `workforce-scheduling-mcp` | `service.name` of spans and metrics |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `localhost:4317` | OTLP/gRPC Collector, `host:port` or URL |
| `SERVICE_VERSION` | `dev` | `service.version` of spans and metrics |
| `ENVIRONMENT` | `local` | `deployment.environment.name` of spans and metrics |

## Running the A2A agent

`cmd/a2a` is a third binary of the same image (`/app/a2a`), on Postgres only. It serves the Agent2Agent JSON-RPC endpoint at `/` and
`/a2a`, the Agent Card at `/.well-known/agent-card.json` and `GET /healthz`; the skills, their levels and what is left out are in
[ADR 0022](docs/adr/0022-a2a-inbound-adapter.md). It is read-only: it holds no Kafka setting, runs no relay, consumer or sweeper
and publishes nothing, so it can run beside `cmd/api` or without it (it reads what `cmd/api` has stored).

| Variable | Default | Meaning |
|---|---|---|
| `A2A_AGENT_URL` | none, required | the public absolute `http(s)` URL of the endpoint, advertised on the card; a local address (`localhost`, a loopback or `0.0.0.0`) or a missing value is a boot error naming it |
| `DATABASE_URL` | none, required | Postgres DSN; a missing value is a boot error, before the listener binds |
| `MIGRATIONS_DATABASE_URL` | `DATABASE_URL` | direct DSN the boot migrations run against |
| `A2A_ADDR` | `:8093` | listen address |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `OTEL_SERVICE_NAME` | `workforce-scheduling-a2a` | `service.name` of spans and metrics |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `localhost:4317` | OTLP/gRPC Collector, `host:port` or URL |
| `SERVICE_VERSION` | `dev` | `service.version` of spans and metrics |
| `ENVIRONMENT` | `local` | `deployment.environment.name` of spans and metrics |

## Disclaimer

This project is a domain-driven design study. It is not associated with, endorsed by or affiliated with any company, and it uses no company's code, data, logos or trademarks. All names, figures and examples are illustrative or synthetic.

## Documentation

| Page | What it holds |
|---|---|
| [ADR 0001](docs/adr/0001-workforce-scheduling-bounded-context.md) | The context, its canvas and boundaries |
| [ADR 0002](docs/adr/0002-scheduled-shift-key.md) | The `scheduled_shift_id` key and its additive migration |
| [ADR 0003](docs/adr/0003-local-copies-consumed-contracts-and-event-catalogue.md) | Planned events published and consumed |
| [ADR 0004](docs/adr/0004-decisions-and-behaviour-moves.md) | Decisions D1 to D9 and the behaviour that moves in |
| [ADR 0005](docs/adr/0005-shift-calendar-model.md) | The shift calendar model: patterns, scheduled shifts, DST rule, events |
| [ADR 0006](docs/adr/0006-application-layer-and-ports.md) | The application layer: ports, unit of work, events inside the unit, the test-only twin, the repository contract |
| [ADR 0007](docs/adr/0007-postgres-persistence.md) | Postgres persistence: schema, both offsets of a shift, the natural key backstop, the keyset index, the unit of work, what is not here yet |
| [ADR 0008](docs/adr/0008-rest-surface.md) | The REST surface: resources, problem slugs and replay classes, idempotency, edge validation, the env vars of `cmd/api` |
| [ADR 0009](docs/adr/0009-cloudevents-events-and-outbox.md) | The shift events as CloudEvents 1.0, the transactional outbox, the Kafka relay, retention and metrics, the AsyncAPI contract |
| [ADR 0010](docs/adr/0010-work-profile-and-qualifications.md) | The work profile and the qualification registry: expiry derived from dates, case-preserved names, the version and event contract, the repository port, privacy |
| [ADR 0011](docs/adr/0011-work-profile-persistence-rest-and-events.md) | The work profile in Postgres, over REST and as events: schema and collation, the lock and the keyset, status classes and replay classes, the two qualification events and what a consumer does with them |
| [ADR 0012](docs/adr/0012-work-rule-policy.md) | The work rule policy of a site: the five values and their ranges, how the longest shift narrows the shift calendar, the Postgres table, `PUT /sites/{site}/work-rules`, the replay classes and the `WorkRulePolicyChanged` event |
| [ADR 0013](docs/adr/0013-work-schedule.md) | The work schedule: the roster of a site drafted in private and published all or nothing, facts in and events out, late changes, the cancelled-shift and time-off decisions, the two exclusion constraints and why they are the database's, the locks that keep a race from becoming a deadlock, the REST resources and the three events |
| [ADR 0014](docs/adr/0014-coverage-and-the-labour-plan-copy.md) | The coverage and the labour plan copy: the pinned producer contract and its key, the version-guarded copy and the claim in one unit of work, published-only gap, the plan that names no shift, the one-statement recompute and its locks, `CoverageGapDetected` and when it is raised, the consumer policy (DLQ, retry, hold) and the three reads |
| [ADR 0015](docs/adr/0015-mcp-inbound-adapter.md) | The MCP server: an inbound adapter over the use cases, thirteen L1 reads and one L3 write, the tool ceiling, who relays, the idempotency guard and the replay classes, `initiated_by` on `SchedulePublished`, the governance tests; the A2A agent that followed is ADR 0022 |
| [ADR 0016](docs/adr/0016-schedule-adherence.md) | Schedule adherence: the two attendance facts of workforce-management and their pinned contract, the copy and its claim in one unit of work, the fact that names no site, the matching of a start and an end to an assignment, the verdict and its precedence, recomputed never patched, the three tolerances as environment, the no show sweeper and its locks, `ScheduleAdherenceMissed` and when it is raised, that adherence is never an input of the schedule, the three reads (no MCP tool yet) |
| [ADR 0017](docs/adr/0017-observability-standard.md) | Observability standard v2: one HTTP chain, database, producer and MCP spans, schedule counters, and no associate id or database text in telemetry |
| [ADR 0018](docs/adr/0018-time-off-requests.md) | Time off requests: the aggregate and its four states, the window as two UTC instants entered as dates in a zone, the closed reason list (no free text, no health reason), approved time off blocking the roster at assignment and publication, an approval refused whole over published assignments, the one lock order between an approval and an assignment, migration 0010, the REST resources, `TimeOffApproved` (and why a cancellation is not announced), no MCP tool yet |
| [ADR 0019](docs/adr/0019-flex-offers.md) | Flex offers: VET over a coverage gap and VTO over a surplus, the window and the closed reason list, acceptance through the use cases of the roster (the same rule slug on a refusal), closing in the unit of work of the change that takes the ground, the offer row as the last lock rank, three events, and the "VET fill rate" |
| [ADR 0020](docs/adr/0020-schedule-proposal.md) | The schedule proposal: a safe `GET /sites/{site}/schedule-proposals` that asks the roster's own assignment rules who may fill the open gaps of a window, the one ordering (fewest minutes in the window, fewest shifts on the day, associate id), the closed list of reasons for a gap left open, why a greedy behind a strategy port now and a solver later, why nothing is stored, the bounds and `truncated`, one read-only snapshot and no lock, REST only |
| [ADR 0021](docs/adr/0021-kpi-data-product.md) | The workforce KPI data product: projector and reports processes, the analytical database, one transaction per event, highest version wins, no associate stored, what is read and what is dead-lettered, the formulas, the overtime share that is not available, and the reports API |
| [ADR 0022](docs/adr/0022-a2a-inbound-adapter.md) | The A2A agent: an inbound adapter over seven read use cases, two L1 skills (`coverage_status`, `attendance_status`) folded by question and not by endpoint, why no write is reachable (publishing is human-commit) and the writes left out one by one, message-only and in-band problems with REST's slugs and statuses, input bounds, telemetry without associate ids, the read-only sensor, the public URL and the gateway split, and why the schedule proposal (L2, a third skill) is not one |
| [ADR 0023](docs/adr/0023-kpi-completion-overtime-and-evaluated-coverage.md) | Completing the KPIs: the optional regular shift of a site's work rules and the overtime of a shift (per shift, never per associate or per week), the policy in effect when an assignment is projected, `CoverageEvaluated` (the first computation and the fully covered keys included) and the coverage report that reads it, and the consumers that ride out a rebalance |
| [MCP tools](docs/mcp/tools.md) | Every tool, the resource and the prompt of `cmd/mcp`, with arguments, levels and refusals |
| [MCP governance](docs/mcp/governance-charter.md) | The rules of the MCP surface and the test that holds each |

## Architecture Decision Records

Twenty-two ADRs under `docs/adr/` (indexed above).

## License

MIT, see [LICENSE](LICENSE).

# MCP tools, resources and prompts

`cmd/mcp` serves MCP over **Streamable HTTP**, stateless, at `/` and `/mcp`, plus `GET /healthz`, on `MCP_ADDR` (default
`:8090`). It is unauthenticated, like the REST API. It runs the use cases of the REST service through
`internal/adapters/inbound/mcp` ([ADR 0015](../adr/0015-mcp-inbound-adapter.md)); the rules that govern the surface are in the
[governance charter](./governance-charter.md). Every tool declares its level under `_meta` `com.warehouse/authority`. The registry
is pinned by `internal/adapters/inbound/mcp/testdata/tool_registry.golden.json`.

A failed call is a result with `isError` true, the text `<slug>: <detail>` and the structured refusal
`{slug, detail, retryable, violations, violation_count}`; the slug is the one of the REST problem for every error the use case raises. Two differences from REST are by design: REST validates a path segment before the use case, so a malformed id in `get_scheduled_shift` answers `invalid-scheduled-shift-id` here where REST answers `invalid-path-parameter`, and the three idempotency slugs and `invalid-initiator` exist only here. A list answers
`{items, nextCursor}` (the cursor is the REST one). `limit` is 1 to 500 and defaults to 100 when omitted; a limit of 0, a negative one or one over 500 is `invalid-list-query`, as in REST.

## Tools

| Tool | Level | Use case | Arguments (`*` required) |
|---|---|---|---|
| `get_scheduled_shift` | L1 | `Service.GetShift` | `scheduled_shift_id`* |
| `list_scheduled_shifts` | L1 | `Service.ListShifts` | `site`*, `from`, `to`, `code`, `status` (SCHEDULED or CANCELLED), `limit`, `cursor` |
| `list_shift_patterns` | L1 | `Service.ListPatterns` | `site`*, `include_retired` |
| `get_shift_pattern` | L1 | `Service.GetPattern` | `site`*, `code`* |
| `get_work_profile` | L1 | `ProfileService.GetProfile` | `associate_id`* |
| `list_work_profiles` | L1 | `ProfileService.ListProfiles` | `site`, `employment`, `qualified_for` and `on` (together), `limit`, `cursor` |
| `get_work_rules` | L1 | `RulesService.GetWorkRules` | `site`* |
| `list_work_rules` | L1 | `RulesService.ListWorkRules` | `limit`, `cursor` |
| `get_work_schedule` | L1 | `ScheduleService.GetSchedule` | `site`*, `from`*, `to`* |
| `list_work_schedules` | L1 | `ScheduleService.ListSchedules` | `site`, `status` (DRAFT or PUBLISHED), `limit`, `cursor` |
| `get_coverage` | L1 | `CoverageService.GetCoverage` | `scheduled_shift_id`*, `path_id`* |
| `list_coverage` | L1 | `CoverageService.ListCoverage` | `site`, `scheduled_shift_id`, `path_id`, `gap` (open or closed), `limit`, `cursor` |
| `list_unmatched_plans` | L1 | `CoverageService.ListUnmatched` | `limit`, `cursor` |
| `publish_work_schedule` | **L3** | `ScheduleService.PublishScheduleInitiatedBy` | `site`*, `from`*, `to`*, `idempotency_key`*, `initiated_by` `{agent}` |

All reads are `readOnlyHint` and `idempotentHint`, closed-world. `publish_work_schedule` is `readOnlyHint` false,
`destructiveHint` false, `idempotentHint` true. It is registered only when the idempotency guard is wired (it always is in
`cmd/mcp`).

### `publish_work_schedule`

Publishes the roster of a site and period, all or nothing: every assignment is judged again against the facts of this moment
and a roster that breaks a rule is refused whole. Call it only for a roster a human approved.

- **Success:** the schedule (`status` PUBLISHED, `version`, `published_at`, `assignment_count`). It raises `SchedulePublished`
  (with `initiated_by {agent, via: "mcp"}` when the caller named itself; the agent is 1 to 128 printable characters) and one `AssociateScheduled` per assignment. **A success means committed and queued in the outbox**: the relay of `cmd/api` delivers the events to Kafka shortly after, so it is not a delivery.
- **Replay:** the same `idempotency_key` with the same `site`, `from` and `to` returns the first answer, marked `_meta`
  `com.warehouse/idempotency-replayed`; the attribution is not part of the comparison.
- **Refusals** (slug, class): `schedule-not-publishable` (retryable: nothing changed and nothing was stored; the structured
  result lists at most 100 `violations` `{code, associate_id, scheduled_shift_id, detail}` and `violation_count` of all),
  `schedule-already-published` and `work-schedule-not-found` (final: stored and replayed), `idempotency-key-reused` (the key with
  other arguments), `idempotency-key-required` and `idempotency-key-invalid`, `invalid-initiator`, `invalid-period` and the
  other problems of the REST publication, `temporarily-unavailable` (retry with the same key).

## Resource and prompt

| Name | What | Maps to |
|---|---|---|
| `coverage://{scheduled_shift_id}/{path_id}` | the coverage of one shift and path as JSON | `get_coverage`: the same use case and answer, a second door to the same row (a duplication kept for now, row 31) |
| prompt `review_roster_before_publishing` | the procedure: read the roster, the rules and the open gaps, ask a human, publish with a unique key and `initiated_by`, report the violations of a refusal and stop | none: the one exception to the one-to-one rule (reads no data) |

## Not here

The A2A agent (ADR 0022) has two read skills of its own, which are not tools and do not count against the ceiling, and no write. No tool assigns, unassigns, opens a schedule, defines rules or writes a profile: those are REST.

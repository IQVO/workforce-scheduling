# MCP governance: workforce-scheduling

The rules of the fleet's MCP servers (one set of standards, each context owning its server) as this server applies them,
and the test that holds each one. The decision is [ADR 0015](../adr/0015-mcp-inbound-adapter.md); the tools are in
[tools](./tools.md). Keywords MUST and SHOULD are used as in RFC 2119.

| # | Rule | Held by |
|---|---|---|
| 1 | The server MUST be an inbound adapter at `internal/adapters/inbound/mcp` that depends on the application and domain layers and on nothing outbound; nothing else imports it. | `TestMCPAdapterDependencyRule` |
| 2 | A tool MUST call an existing use case; it MUST NOT run SQL or hold a rule of its own. | the adapter has no outbound import (rule 1) and the table tests of every tool run it over the in-memory twin |
| 3 | It MUST ship as the separate binary `cmd/mcp`, built from the same composition as `cmd/api` (`internal/composition`); Streamable HTTP only, stateless; no stdio. | `TestStateless*`, `TestBuildDepsWiresEveryUseCaseOfTheSharedComposition`, the integration boot test |
| 4 | The server is unauthenticated, as the fleet is (`no-auth-and-mcp`): no key, no token, no scope. A tool's level is a label, not a permission. | `TestTheHandlerAsksForNoCredential` |
| 5 | Every tool MUST declare one authority level in `_meta` `com.warehouse/authority`: L1 for a fact, L2 for a ranked or proposed action, L3 for a state change; none is L4. A read-only tool is L1 or L2; every other tool is L3. | `TestEveryAgentToolDeclaresAuthority` (and its bite test) |
| 6 | The server MUST have exactly one write, `publish_work_schedule`. A get or list tool MUST be read-only; any other verb is a second write and fails the build. | `TestToolSurface`, `TestSecondWriteSensorFailsOnAWriteVerb` |
| 7 | Tools are named `verb_noun` in snake_case, are described, and are annotated: a read is `readOnlyHint` and `idempotentHint`, the write is not destructive and idempotent, all are closed-world. | `TestToolSurface` |
| 8 | The fleet charter asks for intent-level tools and at most eight of them. **This server breaks both rules on purpose:** its 13 reads are a one-to-one mirror of the 13 REST reads for a first release with no consumer yet, and `get_coverage` duplicates `list_coverage` and the `coverage://` resource. The second reviewer the charter requires above eight tools is the independent review of this change. Before the first release the mirror is replaced or trimmed by intent-level tools (before-first-release row 31; ADR 0015 decision 10). Until then the ceiling is **14** and the set is exact. | `TestToolSurface` |
| 9 | Input schemas MUST be strict: an unknown argument is refused, every argument is described, an optional one says "optional", a required one does not. | `TestToolSurface`, `TestEval_InputSchemasResolveAndConstrain`, `TestEval_ParametersAreDescribed`, `mcp_optional_inputs_test.go` |
| 10 | The registry, with its input and output schemas and `_meta`, MUST be pinned: a change is a reviewed diff of `testdata/tool_registry.golden.json`. | `TestToolRegistryGolden` |
| 11 | A tool name MUST be unique in the fleet. | `TestEval_FleetToolNamesAreGloballyUnique` |
| 12 | A write MUST require `idempotency_key`, guard it in the same unit of work as the write and keep the REST replay classes; a refusal MUST carry the slug of its REST problem. | `TestPublish*`, `TestKeyed*`, `TestEveryMCPProblemDeclaresTheTargetStatusAndClassOfItsRESTTwin` |
| 13 | A write MUST be attributable: `initiated_by` is recorded on the event, `via` is set by the server, and the label grants nothing. | `TestPublishRunsThePublicationUseCaseAndStampsTheAgent`, `TestPublishWithoutInitiatedByStampsNothing` and `TestRESTPublishStampsNoInitiatorOnSchedulePublished` |
| 14 | A resource MUST map to a read tool and a prompt MUST read no data. | `TestTheCoverageResourceIsTheAnswerOfGetCoverage`, `TestTheWorkflowPromptSaysWhenToStop` |
| 15 | Each tool call MUST run in a span `mcp.tool <name>` with its authority; a log line MUST NOT carry a raw model-supplied string. | `TestEveryToolCallRunsInASpanWithItsAuthority`; the one log call strips line breaks inline |
| 16 | The probe MUST NOT be counted as traffic. | `TestTheProbeIsNotCountedByTheRequestDurationHistogram` |

Raising the tool ceiling, adding a write or declaring an L4 tool needs an amendment of ADR 0015 first.

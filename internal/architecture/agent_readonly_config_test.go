package architecture

// The repo's half of the read-only agent sensor (agent_readonly_fitness_test.go and agent_readonly_methods_fitness_test.go are
// the harness template's, verbatim; docs/adr/0022). Only the A2A agent is listed: its charter is READ-ONLY (every skill is L1,
// and publishing a schedule, assigning, deciding time off and answering a flex offer are human-commit actions that no skill
// reaches). The MCP server has one L3 write (publish_work_schedule) and is governed by mcp_authority_fitness_test.go instead, so
// it is not a surface of this sensor (before-first-release row 29).

// agentSurfaces is every read-only agent surface of the service.
var agentSurfaces = []agentSurface{
	{name: "a2a", adapterDir: "../adapters/inbound/a2a", cmdDir: "../../cmd/a2a", reads: agentReads, forbidSibling: "/internal/adapters/inbound/mcp"},
}

// agentReads is the exact method set of the adapter's `Reads` interface (the seam the adapter is built over): the gets and lists
// of the use cases behind the REST reads, and no command.
var agentReads = []string{"GetFlexOffer", "GetSchedule", "GetTimeOff", "ListAdherence", "ListCoverage", "ListFlexOffers", "ListTimeOff"}

// agentGuardedPackages maps the import-path SUFFIX of each guarded package to its allowlist key.
var agentGuardedPackages = map[string]string{
	"/internal/application/usecases":       "usecases",
	"/internal/application/ports":          "ports",
	"/internal/adapters/outbound/postgres": "postgres",
}

// agentAllowedSelectors maps an allowlist key to the identifiers agent sources may reference through it: the query values and
// the typed misses of the seven reads, and nothing else. The use case services themselves are never named (the composition
// root hands the agent the read seam), and the postgres adapter is not named at all.
var agentAllowedSelectors = map[string][]string{
	"usecases": {
		"ScheduleRef", "CoverageQuery", "AdherenceQuery", "TimeOffQuery", "FlexQuery",
		"ErrInvalidListQuery", "ErrScheduleNotFound", "ErrTimeOffNotFound", "ErrFlexOfferNotFound",
	},
	"ports":    {"ErrNotFound"},
	"postgres": {},
}

// agentForbiddenImports are import-path fragments no agent source may use, and why: the fleet's, and this service's own
// write-side adapters (the CloudEvents encoder of the outbox).
var agentForbiddenImports = map[string]string{
	"a2a-go/v2/a2aclient":                "an outbound A2A client (the agent only answers)",
	"github.com/segmentio/kafka-go":      "Kafka: a read-only surface never dials Kafka",
	"/internal/adapters/outbound/kafka":  "Kafka: a read-only surface publishes no fact",
	"/internal/adapters/inbound/kafka":   "the fact consumers: only cmd/api consumes",
	"/internal/adapters/outbound/outbox": "the outbox relay: a read-only surface never publishes",
	"/internal/adapters/outbound/memory": "the in-memory test doubles (real Postgres only at runtime)",
	"/internal/adapters/inbound/http":    "the REST adapter (the inbound adapters are siblings)",
	"/internal/adapters/outbound/events": "the CloudEvents encoder of the outbox: a read-only surface raises no event",
	"/internal/adapters/kafka":           "the CloudEvents and producer helpers: a read-only surface publishes no fact",
	"/internal/application/housekeeping": "the purge and the adherence sweeper: only cmd/api runs them",
}

// agentRepoWriteVerbs are this service's write METHODS on values an agent source can reach: every command of the use case
// services (the calendar, the work profile, the work rules, the work schedule, the time off requests and the flex offers),
// refused on any value like the fleet verbs. A new command is a new name here, before an agent could reach it.
var agentRepoWriteVerbs = []string{
	"PublishSchedule", "PublishScheduleInitiatedBy", "OpenSchedule", "AssignAssociate", "UnassignAssociate",
	"RequestTimeOff", "ApproveTimeOff", "DeclineTimeOff", "CancelTimeOff",
	"OpenFlexOffer", "AcceptFlexOffer", "CloseFlexOffer",
	"SetWorkRules", "RegisterProfile", "ChangeProfileContract", "GrantQualification", "GrantOrRenewQualification", "RevokeQualification",
	"DeclareShift", "ScheduleShift", "ScheduleRange", "RescheduleShift", "CancelShift", "DefinePattern", "RedefinePattern", "RetirePattern",
	"UnitOfWork", "AfterCommit", "Do",
}

// agentWriteVerbAllowances maps an exact selector expression (types.ExprString) to why it is not a write. Empty: no read needs a
// verb name.
var agentWriteVerbAllowances = map[string]string{}

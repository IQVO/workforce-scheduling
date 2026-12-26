// Package mcp is the inbound Model Context Protocol adapter: it exposes this bounded context to the AI ecosystem as a
// second driving adapter over the same application-layer use cases the REST adapter uses. It is built on the official
// MCP Go SDK and served over Streamable HTTP only, stateless.
//
// Per docs/adr/0015 the surface is thirteen L1 read tools (the roster, the work profiles, the work rules, the calendar
// and the coverage read model) and ONE L3 write tool, publish_work_schedule, which runs the use case of
// POST /sites/{site}/work-schedules/{from}/{to}/publications behind the same idempotency guard and replay classes and
// stamps `initiated_by` on the SchedulePublished event. There is no other write: no assign, no unassign, no open, no
// rules and no profile tool.
//
// This package depends inward on the application layer and the domain only, never on an outbound adapter or the REST
// adapter, and nothing else may depend on it (internal/architecture's TestMCPAdapterDependencyRule). The composition
// root (cmd/mcp) wires the use cases. There is no auth of any kind (fleet-wide revert 2026-09-11;
// TestNoAuthMiddlewareReintroduced).
package mcp

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serverName and serverVersion identify this server in the MCP initialize handshake.
const (
	serverName    = "workforce-scheduling-mcp"
	serverVersion = "1.0.0"
)

// instructions is what an MCP client is told about this server at initialize.
const instructions = "Who is scheduled on which dated shift of a site, within its work rules, and does the schedule cover the labour the plan requires. " +
	"Read with get_work_schedule / list_work_schedules (the roster of a site and period), list_scheduled_shifts / get_scheduled_shift and the shift " +
	"patterns of the calendar, get_work_profile / list_work_profiles (contract and qualifications of an associate), get_work_rules / list_work_rules " +
	"(the limits a roster must respect) and get_coverage / list_coverage / list_unmatched_plans (required heads against published heads; " +
	"list_coverage with gap=open lists the open gaps). Every read is L1 and changes nothing. publish_work_schedule is the ONE write (L3): call it only for " +
	"a roster a human approved, send a unique idempotency_key (a retry with the same key and arguments returns the first answer) and name yourself in " +
	"initiated_by so the SchedulePublished event is attributable. A success means the publication is committed and its events are queued in the outbox; the relay delivers them to Kafka shortly after. A refusal lists the violations; fix the roster through the REST API, this server " +
	"offers no tool to assign or unassign. Start with the review_roster_before_publishing prompt."

// NewServer builds the MCP server for this bounded context with every tool, the coverage resource and the workflow
// prompt registered. A tool whose use case is not wired in deps is not registered.
func NewServer(deps Deps) *mcp.Server {
	server := mcp.NewServer(
		&mcp.Implementation{Name: serverName, Version: serverVersion},
		&mcp.ServerOptions{Instructions: instructions},
	)
	deps.registerTools(server)
	deps.registerResources(server)
	deps.registerPrompts(server)
	server.AddReceivingMiddleware(traceRefusedCalls)
	return server
}

// Handler returns the Streamable HTTP handler for the MCP server.
func Handler(server *mcp.Server) http.Handler {
	// Stateless (Agentic Standard v2, AS-4; docs/adr/0015): no Mcp-Session-Id is issued, so the server also answers the
	// 2026-07-28 revision's per-request handshake (server/discover) while legacy initialize clients keep working.
	// Nothing in this adapter relies on cross-call session state: the write carries its own idempotency_key.
	return mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true},
	)
}

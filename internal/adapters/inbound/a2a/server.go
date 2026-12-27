// Package a2a is the inbound Agent2Agent adapter: it exposes this bounded context to the fleet's agent ecosystem as a third
// driving adapter over the same application-layer READ use cases the REST and MCP adapters use. It is built on the official
// A2A Go SDK (a2aproject/a2a-go) and speaks JSON-RPC 2.0 over HTTP, with the Agent Card served at the well-known path.
//
// Per docs/adr/0022-a2a-inbound-adapter.md, A2A is the DELEGATION channel between bounded contexts: an agent client sends a
// goal-shaped skill request as a structured message part and this agent answers from its own state through its own use cases.
// It is not a data-sync channel: facts between contexts still travel exclusively as CloudEvents on Kafka.
//
// The surface is READ-ONLY. Publishing a schedule, assigning an associate, deciding a time off request and opening, accepting
// or closing a flex offer are decisions of a person (L3, human-commit) and no skill reaches them: Deps holds one seam, Reads,
// whose methods are gets and lists, so a write use case cannot even be named from here; this package imports no ports, outbox,
// event sink or Kafka package (internal/architecture's TestAgentSurfacesAreReadOnly). Like the MCP adapter it depends inward on
// the application layer and the domain only, never on an outbound adapter, and nothing else may depend on it. The composition
// root (cmd/a2a) wires the use cases. Domain structs never leak across the message boundary. There is no auth of any kind
// (fleet-wide revert 2026-09-11; TestNoAuthMiddlewareReintroduced).
package a2a

import (
	"context"
	"iter"
	"net/http"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

// contentTypeJSON is the only content type this adapter produces or accepts.
const contentTypeJSON = "application/json"

// agentName is the name of the agent on its card and in its telemetry.
const agentName = "workforce-scheduling"

// Config carries the deployment-specific identity of this agent: the absolute URL clients use to reach its JSON-RPC endpoint
// (advertised on the Agent Card) and the card version. It is supplied by the composition root from A2A_AGENT_URL; the card
// MUST advertise a URL the fleet's agent clients can actually dial, which is never a local address.
type Config struct {
	AgentURL string
	Version  string
}

// Reads is the seam of the agent: the read use cases it answers from, and nothing else. Every method is a get or a list of an
// existing use case (the ones behind the REST reads), so no command, no unit of work and no publication is reachable from the
// skills. TestTheReadsSeamHoldsOnlyGetsAndLists pins the exact set and TestAgentSurfacesAreReadOnly pins it at the source.
type Reads interface {
	GetFlexOffer(ctx context.Context, id string) (views.FlexOfferDetailView, error)
	GetSchedule(ctx context.Context, ref usecases.ScheduleRef) (views.ScheduleDetailView, error)
	GetTimeOff(ctx context.Context, id string) (views.TimeOffView, error)
	ListAdherence(ctx context.Context, q usecases.AdherenceQuery) (views.AdherencePage, error)
	ListCoverage(ctx context.Context, q usecases.CoverageQuery) (views.CoveragePage, error)
	ListFlexOffers(ctx context.Context, q usecases.FlexQuery) (views.FlexOfferPage, error)
	ListTimeOff(ctx context.Context, q usecases.TimeOffQuery) (views.TimeOffPage, error)
}

// Deps is everything the A2A skills need, injected by the composition root. The adapter never constructs an outbound adapter
// itself and holds no write use case at all.
type Deps struct {
	Reads Reads
}

// Card builds this agent's Agent Card (docs/adr/0022). The surface is two curated, goal-shaped READ skills (not one skill per
// endpoint): coverage_status answers "is this site's roster covering the labour the plan requires, and what is open to fill
// the gap" and attendance_status answers "who missed their shift and who is away". Both are L1: facts in the order of their
// key, never a ranking or a proposal. The card declares no security schemes on purpose: this surface is unauthenticated by the
// same fleet-wide decision as REST and MCP; schemes are added here, not in a redesign, if that decision is ever reversed.
func Card(cfg Config) *a2a.AgentCard {
	return &a2a.AgentCard{
		Name: agentName,
		Description: "Workforce Scheduling agent for the Warehouse Management System (read-only): tells whether the roster of a site covers the labour " +
			"the plan requires and which flex offers are open over the gaps, and who missed a shift and who is away on time off. It changes nothing: " +
			"building and releasing a roster, deciding a time off request and answering a flex offer are decisions of a person made through the REST " +
			"API of workforce-scheduling.",
		Version: cfg.Version,
		Provider: &a2a.AgentProvider{
			Org: "IQVO",
			URL: "https://github.com/IQVO/workforce-scheduling",
		},
		SupportedInterfaces: []*a2a.AgentInterface{
			a2a.NewAgentInterface(cfg.AgentURL, a2a.TransportProtocolJSONRPC),
		},
		DefaultInputModes:  []string{contentTypeJSON, "text/plain"},
		DefaultOutputModes: []string{contentTypeJSON, "text/plain"},
		Capabilities:       a2a.AgentCapabilities{Streaming: false},
		Skills:             []a2a.AgentSkill{coverageStatusSkill(), attendanceStatusSkill()},
	}
}

// NewExecutor returns the AgentExecutor that maps an incoming message to a skill and answers with a single agent Message (a
// message-only agent in A2A terms): both skills are request/response reads, so there is no long-running Task lifecycle to
// track. The response carries the caller's contextId (and taskId when the client referenced one) so a delegating saga can
// group its interactions.
func NewExecutor(deps Deps) a2asrv.AgentExecutor {
	return a2asrv.AgentExecutorFunc(func(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
		return func(yield func(a2a.Event, error) bool) {
			yield(answer(ctx, deps, ec), nil)
		}
	})
}

// Handler wires the executor into the transport-agnostic A2A request handler and wraps it in the JSON-RPC 2.0 HTTP handler:
// the only transport this agent ships (docs/adr/0022), mirroring ADR 0015's "Streamable HTTP only" minimalism for MCP.
func Handler(executor a2asrv.AgentExecutor) http.Handler {
	return a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(executor))
}

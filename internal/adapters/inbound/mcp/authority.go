package mcp

import "github.com/modelcontextprotocol/go-sdk/mcp"

// Authority levels (Agentic Standard v2; docs/adr/0015). Every registered tool declares exactly one of these in its
// Meta under authorityMetaKey; the fleet rule is .claude/rules/fleet/agent-authority.md and
// internal/architecture/mcp_authority_fitness_test.go enforces the declaration shape.
//
//   - L1 reads facts of this context and changes nothing (the thirteen read tools). A list in a sort order is a fact.
//   - L3 changes state and a human approval sits between the proposal and the call (publish_work_schedule).
//
// No tool recommends or ranks, so L2 is not declared here (the `unused` linter rejects a constant nothing references);
// no ADR grants L4.
const (
	// authorityMetaKey is the tools/list _meta key carrying a tool's level.
	authorityMetaKey = "com.warehouse/authority"
	// authorityL1 reads facts and changes nothing.
	authorityL1 = "L1"
	// authorityL3 changes state on approval; the call is attributable.
	authorityL3 = "L3"
)

// authorityMeta is the Meta a tool registers to declare its authority level.
func authorityMeta(level string) mcp.Meta { return mcp.Meta{authorityMetaKey: level} }

// closedWorld is the OpenWorldHint of every tool: the world of this server is this context's own data.
var closedWorld = false

// notDestructive is the DestructiveHint of the one write: a publication adds a fact and removes none.
var notDestructive = false

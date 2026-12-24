package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// reviewRosterSOP is the standard operating procedure the review_roster_before_publishing prompt hands to the model. Per
// the charter, prompts encode how to read the results, when to stop and what "done" means: they standardise agent
// behaviour across clients instead of leaving the procedure implicit.
const reviewRosterSOP = `You are helping a planner publish the roster of a site. Use only the MCP tools of this server and never assume state. Publishing is a decision a human takes: this server makes the facts legible and runs the publication, it does not decide who works when, and it has no tool to assign or unassign anybody.

Procedure:
1. Read the roster: get_work_schedule(site, from, to). Only a DRAFT can be published; a PUBLISHED one is final here.
2. Read the limits it must respect: get_work_rules(site). A site without rules is limited by the calendar ceiling alone.
3. Read the coverage: list_coverage(site, gap=open) lists the (scheduled shift, path) rows that still miss heads; get_coverage(scheduled_shift_id, path_id) reads one. A gap is a flag, not an order: report it, do not try to close it.
4. Report to the human: the period, the assignment count, the open gaps, and anything you read that looks wrong. Ask for approval to publish.
5. Only after the human approved, call publish_work_schedule(site, from, to, idempotency_key, initiated_by). Send a NEW unique idempotency_key for this publication and reuse that very key if you must retry the same call; name yourself in initiated_by.

Interpretation:
- schedule-not-publishable lists the violations (the rule broken, the associate and the shift). The roster breaks the scheduling rules and nothing was published: report every violation and stop. The roster is fixed through the REST API by a person, never by retrying with another key.
- schedule-already-published and work-schedule-not-found are final answers for this call: report them.
- temporarily-unavailable and concurrent-update mean nothing was committed: retry with the SAME key.
- A result marked com.warehouse/idempotency-replayed is the first answer of the same call, not a second publication.

Done means: the human has the roster, the open gaps and the outcome (published at a version, or refused with the violations) in plain words.`

// registerPrompts adds the workflow prompt (an operational SOP). It reads no data: it is guidance for the tools above.
func (d Deps) registerPrompts(server *mcp.Server) {
	server.AddPrompt(&mcp.Prompt{
		Name:        "review_roster_before_publishing",
		Description: "Standard operating procedure for reading a roster, its work rules and its coverage gaps, asking a human to approve, publishing it and reading the violations of a refusal.",
	}, func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return &mcp.GetPromptResult{
			Description: "How to review a roster, report its coverage gaps, ask for approval, publish it with an idempotency key and read the violations of a refusal.",
			Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: reviewRosterSOP}}},
		}, nil
	})
}

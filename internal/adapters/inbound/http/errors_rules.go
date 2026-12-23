package http

import (
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
)

// rulesCatalogue holds the problems of the work rule policy and the one of the calendar that the policy
// causes. It is read before the calendar's entries: a missing policy is also a ports.ErrNotFound, which the
// calendar answers as the generic `not-found`.
//
// A policy is replaced, never removed, so nothing a request can do makes a site lose its policy; but the one
// a later request defines, or a change that loosens the limit, can turn a refusal into a success, so every
// answer that depends on the policy is RETRYABLE; a refusal that is a function of the request alone is FINAL.
var rulesCatalogue = []catalogueEntry{
	// A policy is defined by a later request: RETRYABLE.
	{usecases.ErrRulesNotFound, entry(404, "work-rules-not-found", "Work rules not found"), replayRetryable},

	// Another request can change the policy, so the very values may differ from it.
	{rules.ErrNoChange, entry(409, "no-change", "The site already has those work rules"), replayRetryable},

	// A function of the request alone: the bounds do not move with the state.
	{rules.ErrInvalidRules, entry(422, "invalid-work-rules", "Work rules are invalid"), replayFinal},
	// A later change of the policy can raise the limit, and a later request can shorten the window.
	{usecases.ErrShiftExceedsSiteMaximum, entry(422, "shift-exceeds-site-maximum", "The shift is longer than the site's maximum shift"), replayRetryable},
}

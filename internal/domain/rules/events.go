package rules

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Event is a domain event raised by a WorkRulePolicy.
type Event interface {
	// EventName returns the past-tense name of the event.
	EventName() string
}

// WorkRulePolicyChanged is raised when a site's policy is defined and again after every change:
// the first definition and a change are the same event. It carries the whole policy and the version
// the command produced: a consumer keeps the highest version per site.
type WorkRulePolicyChanged struct {
	Site       shared.SiteCode
	Rules      Rules
	Version    shared.Version
	OccurredAt time.Time
}

// EventName returns "WorkRulePolicyChanged".
func (WorkRulePolicyChanged) EventName() string { return "WorkRulePolicyChanged" }

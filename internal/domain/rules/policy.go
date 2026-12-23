package rules

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// WorkRulePolicy is the work rules of one site. Its identity is the site code. Every effective
// command bumps the version by one and raises WorkRulePolicyChanged; a refused command changes
// nothing and raises nothing. A policy is replaced, never removed.
type WorkRulePolicy struct {
	site      shared.SiteCode
	rules     Rules
	version   shared.Version
	definedAt time.Time
	updatedAt time.Time
	events    []Event
}

// Define creates the policy of a site at version 1 and raises WorkRulePolicyChanged. now stamps
// defined-at and updated-at and must not be the zero time. Whether a policy exists already is for
// the caller to check.
func Define(site shared.SiteCode, r Rules, now time.Time) (*WorkRulePolicy, error) {
	if !site.Valid() {
		return nil, shared.ErrInvalidSiteCode
	}
	if now.IsZero() {
		return nil, ErrInvalidInstant
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	p := &WorkRulePolicy{site: site, rules: r, version: 1, definedAt: now, updatedAt: now}
	p.raise(now)
	return p, nil
}

// Change replaces the five values together, bumps the version and raises WorkRulePolicyChanged.
// Rules equal to the current ones are ErrNoChange. A now earlier than the last change (clocks of
// two instances differ) is taken as that last change: the policy and its events never go back in
// time.
func (p *WorkRulePolicy) Change(r Rules, now time.Time) error {
	if now.IsZero() {
		return ErrInvalidInstant
	}
	if err := r.Validate(); err != nil {
		return err
	}
	if r == p.rules {
		return ErrNoChange
	}
	if now.Before(p.updatedAt) {
		now = p.updatedAt
	}
	p.rules = r
	p.version = p.version.Next()
	p.updatedAt = now
	p.raise(now)
	return nil
}

func (p *WorkRulePolicy) raise(at time.Time) {
	p.events = append(p.events, WorkRulePolicyChanged{Site: p.site, Rules: p.rules, Version: p.version, OccurredAt: at})
}

// PullEvents returns the events raised since the last call and forgets them.
func (p *WorkRulePolicy) PullEvents() []Event {
	events := p.events
	p.events = nil
	return events
}

// Site returns the site the policy belongs to.
func (p WorkRulePolicy) Site() shared.SiteCode { return p.site }

// Rules returns the five values.
func (p WorkRulePolicy) Rules() Rules { return p.rules }

// MaxShiftMinutes returns the longest shift the site accepts, in minutes.
func (p WorkRulePolicy) MaxShiftMinutes() int { return p.rules.MaxShiftMinutes }

// Version returns the version of the policy.
func (p WorkRulePolicy) Version() shared.Version { return p.version }

// DefinedAt returns the time the policy was first defined.
func (p WorkRulePolicy) DefinedAt() time.Time { return p.definedAt }

// UpdatedAt returns the time of the last effective change.
func (p WorkRulePolicy) UpdatedAt() time.Time { return p.updatedAt }

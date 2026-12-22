package profile

import (
	"cmp"
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// WorkProfile is the work profile of one associate. Its identity is the associate id. Every
// effective command bumps the version by one; a refused command changes nothing.
type WorkProfile struct {
	associate      shared.AssociateId
	contract       Contract
	qualifications map[shared.QualificationName]Qualification
	version        shared.Version
	registeredAt   time.Time
	updatedAt      time.Time
	events         []Event
}

// Register creates the profile of an associate at version 1. now stamps registered-at and
// updated-at and must not be the zero time. No event is raised. Whether a profile exists already is
// for the caller to check (ErrProfileExists).
func Register(now time.Time, associate shared.AssociateId, c Contract) (*WorkProfile, error) {
	if !associate.Valid() {
		return nil, shared.ErrInvalidAssociateId
	}
	if now.IsZero() {
		return nil, ErrInvalidInstant
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &WorkProfile{
		associate: associate, contract: c, qualifications: map[shared.QualificationName]Qualification{},
		version: 1, registeredAt: now, updatedAt: now,
	}, nil
}

// ChangeContract replaces the home site, the employment type, the contracted weekly minutes and the
// engagement end date together. A contract equal to the current one is ErrNoChange. No event is raised.
func (p *WorkProfile) ChangeContract(now time.Time, c Contract) error {
	if now.IsZero() {
		return ErrInvalidInstant
	}
	if err := c.validate(); err != nil {
		return err
	}
	if c == p.contract {
		return ErrNoChange
	}
	p.contract = c
	p.bump(now)
	return nil
}

// bump moves the version and the update time after an effective change.
func (p *WorkProfile) bump(now time.Time) {
	p.version = p.version.Next()
	p.updatedAt = now
}

// PullEvents returns the events raised since the last call and forgets them.
func (p *WorkProfile) PullEvents() []Event {
	events := p.events
	p.events = nil
	return events
}

// AssociateId returns the id of the associate.
func (p WorkProfile) AssociateId() shared.AssociateId { return p.associate }

// Contract returns the contract fields.
func (p WorkProfile) Contract() Contract { return p.contract }

// HomeSite returns the home site.
func (p WorkProfile) HomeSite() shared.SiteCode { return p.contract.HomeSite }

// Employment returns the employment type.
func (p WorkProfile) Employment() EmploymentType { return p.contract.Employment }

// ContractedWeeklyMinutes returns the contracted minutes a week.
func (p WorkProfile) ContractedWeeklyMinutes() int { return p.contract.WeeklyMinutes }

// EngagementEndsOn returns the last day of the engagement, the zero date when there is none.
func (p WorkProfile) EngagementEndsOn() shared.LocalDate { return p.contract.EngagementEndsOn }

// Version returns the version of the profile.
func (p WorkProfile) Version() shared.Version { return p.version }

// RegisteredAt returns the time the profile was registered.
func (p WorkProfile) RegisteredAt() time.Time { return p.registeredAt }

// UpdatedAt returns the time of the last effective change.
func (p WorkProfile) UpdatedAt() time.Time { return p.updatedAt }

// Qualifications returns the qualifications held, expired ones included, sorted by name.
func (p WorkProfile) Qualifications() []Qualification {
	out := make([]Qualification, 0, len(p.qualifications))
	for _, q := range p.qualifications {
		out = append(out, q)
	}
	slices.SortFunc(out, func(a, b Qualification) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

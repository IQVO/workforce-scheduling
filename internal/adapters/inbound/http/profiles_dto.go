package http

import (
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

// qualificationBody is one qualification of a profile; valid_until is left out when it does not expire.
type qualificationBody struct {
	Name       string `json:"name"`
	ValidFrom  string `json:"valid_from"`
	ValidUntil string `json:"valid_until,omitempty"`
}

// profileBody is a work profile as the API answers it: the contract, EVERY qualification (expired ones
// included, sorted by name, never null), the version and the two instants in UTC. engagement_ends_on is
// left out for an employee.
type profileBody struct {
	AssociateID             string              `json:"associate_id"`
	HomeSite                string              `json:"home_site"`
	Employment              string              `json:"employment"`
	ContractedWeeklyMinutes int                 `json:"contracted_weekly_minutes"`
	EngagementEndsOn        string              `json:"engagement_ends_on,omitempty"`
	Qualifications          []qualificationBody `json:"qualifications"`
	Version                 int64               `json:"version"`
	RegisteredAt            string              `json:"registered_at"`
	UpdatedAt               string              `json:"updated_at"`
}

// profilePageBody is one page of a listing: {items, nextCursor}, the fleet's only collection shape.
type profilePageBody struct {
	Items      []profileBody `json:"items"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

func toProfileBody(v views.WorkProfileView) profileBody {
	quals := make([]qualificationBody, 0, len(v.Qualifications))
	for _, q := range v.Qualifications {
		quals = append(quals, qualificationBody{Name: q.Name, ValidFrom: q.ValidFrom, ValidUntil: q.ValidUntil})
	}
	return profileBody{
		AssociateID: v.AssociateId, HomeSite: v.HomeSite, Employment: v.Employment, ContractedWeeklyMinutes: v.ContractedWeeklyMinutes,
		EngagementEndsOn: v.EngagementEndsOn, Qualifications: quals, Version: v.Version, RegisteredAt: v.RegisteredAt, UpdatedAt: v.UpdatedAt,
	}
}

func toProfileBodies(in []views.WorkProfileView) []profileBody {
	out := make([]profileBody, 0, len(in))
	for _, v := range in {
		out = append(out, toProfileBody(v))
	}
	return out
}

// contractRequest is the contract part of a profile: the body of a change, and of a registration beside
// the associate id. ContractedWeeklyMinutes is a pointer because 0 is a valid contract: a body that does
// not say is refused, not read as 0.
type contractRequest struct {
	HomeSite                string `json:"home_site"`
	Employment              string `json:"employment"`
	ContractedWeeklyMinutes *int   `json:"contracted_weekly_minutes"`
	EngagementEndsOn        string `json:"engagement_ends_on"`
}

// registerProfileRequest is the body of POST /work-profiles.
type registerProfileRequest struct {
	AssociateID string `json:"associate_id"`
	contractRequest
}

// grantRequest is the body of POST /work-profiles/{associate_id}/qualifications.
type grantRequest struct {
	Name       string `json:"name"`
	ValidFrom  string `json:"valid_from"`
	ValidUntil string `json:"valid_until"`
}

// revokeRequest is the body of POST /work-profiles/{associate_id}/qualification-revocations.
type revokeRequest struct {
	Name string `json:"name"`
}

// spec reads the contract of a request; a missing number of minutes is refused here.
func (c contractRequest) spec() (usecases.ProfileContractSpec, error) {
	if c.ContractedWeeklyMinutes == nil {
		return usecases.ProfileContractSpec{}, errMissingMinutes
	}
	return usecases.ProfileContractSpec{
		HomeSite: c.HomeSite, Employment: c.Employment, ContractedWeeklyMinutes: *c.ContractedWeeklyMinutes, EngagementEndsOn: c.EngagementEndsOn,
	}, nil
}

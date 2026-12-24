package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

type getProfileInput struct {
	AssociateID string `json:"associate_id" jsonschema:"the opaque id of the associate (e.g. EMP-1042)"`
}

type listProfilesInput struct {
	Site         string `json:"site,omitempty" jsonschema:"optional home site to narrow to (e.g. WH1)"`
	Employment   string `json:"employment,omitempty" jsonschema:"optional employment type to narrow to: EMPLOYEE or AGENCY"`
	QualifiedFor string `json:"qualified_for,omitempty" jsonschema:"optional qualification (e.g. PICK) the profiles must hold; goes together with on"`
	On           string `json:"on,omitempty" jsonschema:"optional day, YYYY-MM-DD, the qualification must be held on; goes together with qualified_for"`
	Limit        *int   `json:"limit,omitempty" jsonschema:"optional page size, 1 to 500 (omit it for 100)"`
	Cursor       string `json:"cursor,omitempty" jsonschema:"optional nextCursor of the previous page"`
}

type getRulesInput struct {
	Site string `json:"site" jsonschema:"the site code (e.g. WH1) whose work rules to read"`
}

type listRulesInput struct {
	Limit  *int   `json:"limit,omitempty" jsonschema:"optional page size, 1 to 500 (omit it for 100)"`
	Cursor string `json:"cursor,omitempty" jsonschema:"optional nextCursor of the previous page"`
}

func (d Deps) getWorkProfile(ctx context.Context, in getProfileInput) (profileOut, error) {
	v, err := d.Profiles.GetProfile(ctx, in.AssociateID)
	if err != nil {
		return profileOut{}, err
	}
	return toProfile(v), nil
}

func (d Deps) listWorkProfiles(ctx context.Context, in listProfilesInput) (pageOut[profileOut], error) {
	limit, err := limitOf(in.Limit)
	if err != nil {
		return pageOut[profileOut]{}, err
	}
	page, err := d.Profiles.ListProfiles(ctx, usecases.ProfileQuery{
		Site: in.Site, Employment: in.Employment, QualifiedFor: in.QualifiedFor, On: in.On, Limit: limit, Cursor: in.Cursor,
	})
	if err != nil {
		return pageOut[profileOut]{}, err
	}
	return profilePage(page), nil
}

func (d Deps) getWorkRules(ctx context.Context, in getRulesInput) (workRulesOut, error) {
	v, err := d.Rules.GetWorkRules(ctx, in.Site)
	if err != nil {
		return workRulesOut{}, err
	}
	return toWorkRules(v), nil
}

func (d Deps) listWorkRules(ctx context.Context, in listRulesInput) (pageOut[workRulesOut], error) {
	limit, err := limitOf(in.Limit)
	if err != nil {
		return pageOut[workRulesOut]{}, err
	}
	page, err := d.Rules.ListWorkRules(ctx, usecases.RulesQuery{Limit: limit, Cursor: in.Cursor})
	if err != nil {
		return pageOut[workRulesOut]{}, err
	}
	return workRulesPage(page), nil
}

// registerProfileTools adds the two reads of the work profile of an associate: the contract and the qualifications.
func (d Deps) registerProfileTools(server *mcp.Server) {
	if d.Profiles == nil {
		return
	}
	addRead(server, &mcp.Tool{
		Name:        "get_work_profile",
		Description: "Return the work profile of one associate: home site, employment type, contracted weekly minutes, the engagement end of an agency worker and every qualification with its validity window (expired ones included). Read-only. Fails with profile-not-found when the associate has no profile.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getWorkProfile)

	addRead(server, &mcp.Tool{
		Name:        "list_work_profiles",
		Description: "List work profiles ordered by associate id, one keyset page at a time, optionally narrowed to a home site, an employment type, or the associates that hold a qualification on a day (qualified_for and on go together). Read-only. The page carries nextCursor when there is more.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listWorkProfiles)
}

// registerRulesTools adds the two reads of the work rules of a site: the limits a roster must respect.
func (d Deps) registerRulesTools(server *mcp.Server) {
	if d.Rules == nil {
		return
	}
	addRead(server, &mcp.Tool{
		Name:        "get_work_rules",
		Description: "Return the work rules of one site: the longest shift, the shortest rest between two shifts, the most minutes of a week, the most days in a row and the notice days a published roster is changed without being late. Read-only. Fails with work-rules-not-found when the site has none (it is then limited by the calendar ceiling alone).",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getWorkRules)

	addRead(server, &mcp.Tool{
		Name:        "list_work_rules",
		Description: "List the work rules of every site that has them, ordered by site, one keyset page at a time. Read-only. The page carries nextCursor when there is more.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listWorkRules)
}

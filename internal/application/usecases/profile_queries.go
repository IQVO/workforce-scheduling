package usecases

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// GetProfile returns the work profile of an associate.
func (s *ProfileService) GetProfile(ctx context.Context, associateId string) (views.WorkProfileView, error) {
	id, err := shared.NewAssociateId(associateId)
	if err != nil {
		return views.WorkProfileView{}, err
	}
	p, err := s.d.Profiles.Get(ctx, id)
	if err != nil {
		return views.WorkProfileView{}, notFound(err, profileWhat(id))
	}
	return toProfileView(p), nil
}

// ListProfiles serves one keyset page ordered by associate id (bytewise) ascending, strictly after
// the opaque cursor of the query.
func (s *ProfileService) ListProfiles(ctx context.Context, q ProfileQuery) (views.WorkProfilePage, error) {
	f, err := profileFilter(q)
	if err != nil {
		return views.WorkProfilePage{}, err
	}
	n := f.Limit
	f.Limit = n + 1
	rows, err := s.d.Profiles.List(ctx, f)
	if err != nil {
		return views.WorkProfilePage{}, err
	}
	page := views.WorkProfilePage{Items: make([]views.WorkProfileView, 0, min(n, len(rows)))}
	for i, p := range rows {
		if i == n {
			page.NextCursor = encodeProfileCursor(rows[n-1].AssociateId())
			break
		}
		page.Items = append(page.Items, toProfileView(p))
	}
	return page, nil
}

// ListQualified serves the profiles that hold the qualification on the day, optionally at one home
// site, in the order and with the paging of ListProfiles.
func (s *ProfileService) ListQualified(ctx context.Context, q QualifiedQuery) (views.WorkProfilePage, error) {
	if _, err := shared.NewQualificationName(q.Qualification); err != nil {
		return views.WorkProfilePage{}, err
	}
	if _, err := shared.ParseLocalDate(q.On); err != nil {
		return views.WorkProfilePage{}, err
	}
	return s.ListProfiles(ctx, ProfileQuery{
		Site: q.Site, QualifiedFor: q.Qualification, On: q.On, Limit: q.Limit, Cursor: q.Cursor,
	})
}

// profileFilter reads and checks a query.
func profileFilter(q ProfileQuery) (repository.ProfileFilter, error) {
	var f repository.ProfileFilter
	var err error
	if q.Site != "" {
		if f.Site, err = shared.NewSiteCode(q.Site); err != nil {
			return f, err
		}
	}
	if f.Limit, err = listLimit(q.Limit); err != nil {
		return f, err
	}
	if f.Employment, err = listEmployment(q.Employment); err != nil {
		return f, err
	}
	if f.QualifiedFor, f.On, err = qualifiedOn(q.QualifiedFor, q.On); err != nil {
		return f, err
	}
	f.After, err = decodeProfileCursor(q.Cursor)
	return f, err
}

func listEmployment(v string) (profile.EmploymentType, error) {
	switch e := profile.EmploymentType(v); e {
	case "", profile.Employee, profile.Agency:
		return e, nil
	default:
		return "", fmt.Errorf("%w: employment must be EMPLOYEE or AGENCY", ErrInvalidListQuery)
	}
}

// qualifiedOn reads the qualification and the day, which go together.
func qualifiedOn(name, on string) (shared.QualificationName, shared.LocalDate, error) {
	if name == "" && on == "" {
		return "", shared.LocalDate{}, nil
	}
	if name == "" || on == "" {
		return "", shared.LocalDate{}, fmt.Errorf("%w: qualified_for and on go together", ErrInvalidListQuery)
	}
	n, err := shared.NewQualificationName(name)
	if err != nil {
		return "", shared.LocalDate{}, err
	}
	d, err := shared.ParseLocalDate(on)
	return n, d, err
}

type profileCursorToken struct {
	Id string `json:"a"`
}

func encodeProfileCursor(id shared.AssociateId) string {
	raw, _ := json.Marshal(profileCursorToken{Id: id.String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeProfileCursor(cursor string) (shared.AssociateId, error) {
	if cursor == "" {
		return "", nil
	}
	bad := fmt.Errorf("%w: cursor is not a valid page token", ErrInvalidListQuery)
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", bad
	}
	var tok profileCursorToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return "", bad
	}
	id := shared.AssociateId(tok.Id)
	if !id.Valid() {
		return "", bad
	}
	return id, nil
}

package http

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// errMissingMinutes answers a contract body that does not say how many minutes a week: 0 is a valid
// contract, so a missing number is refused instead of read as one.
var errMissingMinutes = fmt.Errorf("%w: contracted_weekly_minutes is required", profile.ErrInvalidContractedMinutes)

func profileLocation(id string) string { return "/work-profiles/" + url.PathEscape(id) }

// The identifiers of a request are taken exactly as written: a value with surrounding whitespace would be
// trimmed by the domain and name another associate or qualification than the caller typed, so the edge
// refuses it. The domain's own rule (1 to 64 bytes of valid UTF-8, no control character) follows, and so does
// one more: U+FFFD. Go's JSON decoder turns a lone surrogate (`"\ud800"`) into U+FFFD, a valid character, so the
// stored value would differ from the one the caller sent with no error; no identifier or certification holds
// the character, so it is refused instead.

// hasReplacementCharacter reports whether s holds U+FFFD, written as an escape, as the character or as a
// lone surrogate.
func hasReplacementCharacter(s string) bool { return strings.ContainsRune(s, utf8.RuneError) }

func exactAssociate(raw string) error {
	id, err := shared.NewAssociateId(raw)
	if err == nil && (id.String() != raw || hasReplacementCharacter(raw)) {
		err = shared.ErrInvalidAssociateId
	}
	return err
}

func exactQualification(raw string) error {
	name, err := shared.NewQualificationName(raw)
	if err == nil && (name.String() != raw || hasReplacementCharacter(raw)) {
		err = shared.ErrInvalidQualificationName
	}
	return err
}

func exactSite(raw string) error {
	site, err := shared.NewSiteCode(raw)
	if err == nil && (site.String() != raw || hasReplacementCharacter(raw)) {
		err = shared.ErrInvalidSiteCode
	}
	return err
}

// pathAssociate reads {associate_id}: the decoded value, which must be a canonical associate id.
func pathAssociate(r *http.Request) (string, error) {
	raw, err := pathParam(r, "associate_id")
	if err != nil {
		return "", err
	}
	if err := exactAssociate(raw); err != nil {
		return "", invalidPath("associate_id", err)
	}
	return raw, nil
}

// handleRegisterProfile is POST /work-profiles (RegisterProfile).
func (s *Server) handleRegisterProfile(w http.ResponseWriter, r *http.Request) {
	var req registerProfileRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	spec, err := req.spec()
	if err == nil {
		err = exactAssociate(req.AssociateID)
	}
	if err == nil {
		err = exactSite(req.HomeSite)
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Profiles.RegisterProfile(r.Context(), usecases.RegisterProfileCmd{AssociateId: req.AssociateID, ProfileContractSpec: spec})
	if err != nil {
		writeError(w, r, err)
		return
	}
	created(w, profileLocation(v.AssociateId), toProfileBody(v))
}

// handleGetProfile is GET /work-profiles/{associate_id} (GetProfile).
func (s *Server) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	id, err := pathAssociate(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Profiles.GetProfile(r.Context(), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toProfileBody(v))
}

// handleChangeContract is PUT /work-profiles/{associate_id}/contract (ChangeProfileContract): a full replace
// of the four contract fields.
func (s *Server) handleChangeContract(w http.ResponseWriter, r *http.Request) {
	id, err := pathAssociate(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req contractRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	spec, err := req.spec()
	if err == nil {
		err = exactSite(req.HomeSite)
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Profiles.ChangeProfileContract(r.Context(), usecases.ChangeProfileContractCmd{AssociateId: id, ProfileContractSpec: spec})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toProfileBody(v))
}

// handleGrantQualification is POST /work-profiles/{associate_id}/qualifications (GrantQualification): 201
// when the associate did not hold the name, 200 when its window was renewed. The name travels in the body,
// never in a path.
func (s *Server) handleGrantQualification(w http.ResponseWriter, r *http.Request) {
	id, err := pathAssociate(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req grantRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if err := exactQualification(req.Name); err != nil {
		writeError(w, r, err)
		return
	}
	v, renewed, err := s.Profiles.GrantOrRenewQualification(r.Context(), usecases.GrantQualificationCmd{
		AssociateId: id, Qualification: req.Name, ValidFrom: req.ValidFrom, ValidUntil: req.ValidUntil,
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	if renewed {
		writeJSON(w, http.StatusOK, toProfileBody(v))
		return
	}
	created(w, profileLocation(v.AssociateId), toProfileBody(v))
}

// handleRevokeQualification is POST /work-profiles/{associate_id}/qualification-revocations
// (RevokeQualification).
func (s *Server) handleRevokeQualification(w http.ResponseWriter, r *http.Request) {
	id, err := pathAssociate(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req revokeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if err := exactQualification(req.Name); err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Profiles.RevokeQualification(r.Context(), id, req.Name)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toProfileBody(v))
}

// handleListProfiles is GET /work-profiles (ListProfiles): site, employment, qualified_for with on, limit
// and cursor, keyset paged by associate id.
func (s *Server) handleListProfiles(w http.ResponseWriter, r *http.Request) {
	q, err := profileQuery(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	page, err := s.Profiles.ListProfiles(r.Context(), q)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, profilePageBody{Items: toProfileBodies(page.Items), NextCursor: page.NextCursor})
}

// profileQuery reads the query string of a listing. The day is checked here, before the use case; that
// qualified_for and on go together is the use case's rule (400 invalid-list-query).
func profileQuery(r *http.Request) (usecases.ProfileQuery, error) {
	var q usecases.ProfileQuery
	if name := unknownParam(r, "site", "employment", "qualified_for", "on", "limit", "cursor"); name != "" {
		return q, errUnknownQuery(name)
	}
	var err error
	if q.Site, err = singleQuery(r, "site"); err != nil {
		return q, err
	}
	if q.Site != "" && exactSite(q.Site) != nil {
		return q, invalidQuery("site", "must be a valid site code, written exactly (no surrounding whitespace)")
	}
	if q.Employment, err = singleQuery(r, "employment"); err != nil {
		return q, err
	}
	if q.QualifiedFor, err = singleQuery(r, "qualified_for"); err != nil {
		return q, err
	}
	if q.QualifiedFor != "" && exactQualification(q.QualifiedFor) != nil {
		return q, invalidQuery("qualified_for", "must be a valid qualification name, written exactly (no surrounding whitespace)")
	}
	if q.On, err = queryDate(r, "on"); err != nil {
		return q, err
	}
	if q.Cursor, err = singleQuery(r, "cursor"); err != nil {
		return q, err
	}
	q.Limit, err = queryLimit(r)
	return q, err
}

package http

import (
	"net/http"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// handleListCoverage is GET /coverage (ListCoverage): site, scheduled_shift_id, path_id and gap with limit and cursor,
// keyset paged by the bytes of (site, scheduled shift id, path).
func (s *Server) handleListCoverage(w http.ResponseWriter, r *http.Request) {
	q, err := coverageQuery(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	page, err := s.Coverage.ListCoverage(r.Context(), q)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toCoveragePageBody(page))
}

// handleGetCoverage is GET /coverage/{scheduled_shift_id}/{path_id} (GetCoverage).
func (s *Server) handleGetCoverage(w http.ResponseWriter, r *http.Request) {
	shift, err := pathShiftParam(r, "scheduled_shift_id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	path, err := pathParam(r, "path_id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := exactQualification(path); err != nil {
		writeError(w, r, invalidPath("path_id", err))
		return
	}
	v, err := s.Coverage.GetCoverage(r.Context(), shift, path)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toCoverageBody(v))
}

// handleListUnmatchedPlans is GET /coverage/unmatched (ListUnmatchedPlans): the stored labour plans that name no
// scheduled shift, with the count of all of them, keyset paged by the bytes of (site, shift id, path).
func (s *Server) handleListUnmatchedPlans(w http.ResponseWriter, r *http.Request) {
	if name := unknownParam(r, "limit", "cursor"); name != "" {
		writeError(w, r, errUnknownQuery(name))
		return
	}
	cursor, err := singleQuery(r, "cursor")
	if err != nil {
		writeError(w, r, err)
		return
	}
	limit, err := queryLimit(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	page, err := s.Coverage.ListUnmatched(r.Context(), limit, cursor)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toUnmatchedPageBody(page))
}

// pathShiftParam reads the named path parameter and validates it as a scheduled shift id.
func pathShiftParam(r *http.Request, name string) (string, error) {
	raw, err := pathParam(r, name)
	if err != nil {
		return "", err
	}
	if _, err := shared.NewScheduledShiftId(raw); err != nil {
		return "", invalidPath(name, err)
	}
	return raw, nil
}

// coverageQuery reads the query string of the listing. Each value is checked here, written exactly, before the use
// case; that gap is open or closed is the use case's rule (400 invalid-list-query).
func coverageQuery(r *http.Request) (usecases.CoverageQuery, error) {
	var q usecases.CoverageQuery
	if name := unknownParam(r, "site", "scheduled_shift_id", "path_id", "gap", "limit", "cursor"); name != "" {
		return q, errUnknownQuery(name)
	}
	var err error
	if q.Site, err = singleQuery(r, "site"); err != nil {
		return q, err
	}
	if q.Site != "" && exactSite(q.Site) != nil {
		return q, invalidQuery("site", "must be a valid site code, written exactly (no surrounding whitespace)")
	}
	if q.ScheduledShiftId, err = singleQuery(r, "scheduled_shift_id"); err != nil {
		return q, err
	}
	if _, present := r.URL.Query()["scheduled_shift_id"]; present {
		if _, perr := shared.NewScheduledShiftId(q.ScheduledShiftId); perr != nil {
			return q, invalidQuery("scheduled_shift_id", "must be a canonical lower-case version 7 uuid")
		}
	}
	if q.PathId, err = singleQuery(r, "path_id"); err != nil {
		return q, err
	}
	if _, present := r.URL.Query()["path_id"]; present && exactQualification(q.PathId) != nil {
		return q, invalidQuery("path_id", "must be a valid process path id, written exactly (no surrounding whitespace)")
	}
	if q.Gap, err = singleQuery(r, "gap"); err != nil {
		return q, err
	}
	if q.Cursor, err = singleQuery(r, "cursor"); err != nil {
		return q, err
	}
	q.Limit, err = queryLimit(r)
	return q, err
}

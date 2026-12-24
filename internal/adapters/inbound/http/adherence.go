package http

import (
	"net/http"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// handleListAdherence is GET /adherence (ListAdherence): site, associate_id, scheduled_shift_id, status and the shift dates
// from and to (the local days of the site, both inclusive) with limit and cursor, keyset paged by the bytes of (site,
// scheduled shift id, associate).
func (s *Server) handleListAdherence(w http.ResponseWriter, r *http.Request) {
	q, err := adherenceQuery(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	page, err := s.Adherence.ListAdherence(r.Context(), q)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAdherencePageBody(page))
}

// handleGetAdherence is GET /adherence/{scheduled_shift_id}/{associate_id} (GetAdherence).
func (s *Server) handleGetAdherence(w http.ResponseWriter, r *http.Request) {
	shift, err := pathShiftParam(r, "scheduled_shift_id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	who, err := pathParam(r, "associate_id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := exactAssociate(who); err != nil {
		writeError(w, r, invalidPath("associate_id", err))
		return
	}
	v, err := s.Adherence.GetAdherence(r.Context(), shift, who)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAdherenceBody(v))
}

// handleListUnmatchedAttendance is GET /adherence/unmatched (ListUnmatchedAttendance): the stored attendance facts that
// named no site, with the count of all of them, keyset paged by the bytes of their CloudEvents id.
func (s *Server) handleListUnmatchedAttendance(w http.ResponseWriter, r *http.Request) {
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
	page, err := s.Adherence.ListUnmatched(r.Context(), limit, cursor)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toUnmatchedAttendancePageBody(page))
}

// adherenceQuery reads the query string of the listing. Each value is checked here, written exactly, before the use case;
// that the status is one of the six, and that to is not before from, is the use case's rule (400 invalid-list-query).
func adherenceQuery(r *http.Request) (usecases.AdherenceQuery, error) {
	var q usecases.AdherenceQuery
	if name := unknownParam(r, "site", "associate_id", "scheduled_shift_id", "status", "from", "to", "limit", "cursor"); name != "" {
		return q, errUnknownQuery(name)
	}
	var err error
	if q.Site, err = singleQuery(r, "site"); err != nil {
		return q, err
	}
	if _, present := r.URL.Query()["site"]; present && exactSite(q.Site) != nil {
		return q, invalidQuery("site", "must be a valid site code, written exactly (no surrounding whitespace)")
	}
	if q.AssociateId, err = singleQuery(r, "associate_id"); err != nil {
		return q, err
	}
	if _, present := r.URL.Query()["associate_id"]; present && exactAssociate(q.AssociateId) != nil {
		return q, invalidQuery("associate_id", "must be a valid associate id, written exactly (no surrounding whitespace)")
	}
	if q.ScheduledShiftId, err = singleQuery(r, "scheduled_shift_id"); err != nil {
		return q, err
	}
	if _, present := r.URL.Query()["scheduled_shift_id"]; present {
		if _, perr := shared.NewScheduledShiftId(q.ScheduledShiftId); perr != nil {
			return q, invalidQuery("scheduled_shift_id", "must be a canonical lower-case version 7 uuid")
		}
	}
	return adherenceQueryTail(r, q)
}

func adherenceQueryTail(r *http.Request, q usecases.AdherenceQuery) (usecases.AdherenceQuery, error) {
	var err error
	if q.Status, err = singleQuery(r, "status"); err != nil {
		return q, err
	}
	if q.From, err = queryDate(r, "from"); err != nil {
		return q, err
	}
	if q.To, err = queryDate(r, "to"); err != nil {
		return q, err
	}
	if q.Cursor, err = singleQuery(r, "cursor"); err != nil {
		return q, err
	}
	q.Limit, err = queryLimit(r)
	return q, err
}

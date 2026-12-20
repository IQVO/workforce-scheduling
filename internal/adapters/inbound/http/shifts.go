package http

import (
	"net/http"
	"net/url"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

func shiftLocation(id string) string { return "/scheduled-shifts/" + url.PathEscape(id) }

// handleCreateShift is POST /sites/{site}/scheduled-shifts: ScheduleShift when the body names a
// pattern_code, DeclareShift otherwise. The two shapes never mix.
func (s *Server) handleCreateShift(w http.ResponseWriter, r *http.Request) {
	site, err := pathSite(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req createShiftRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	var v views.ShiftView
	if req.PatternCode != "" {
		v, err = s.scheduleFromPattern(r, site, req)
	} else {
		v, err = s.declareOneOff(r, site, req)
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	created(w, shiftLocation(v.Id), toShiftBody(v))
}

func (s *Server) scheduleFromPattern(r *http.Request, site string, req createShiftRequest) (views.ShiftView, error) {
	if req.Code != "" || req.Start != "" || req.End != "" || len(req.Breaks) > 0 {
		return views.ShiftView{}, errInvalidShiftRequest
	}
	return s.Service.ScheduleShift(r.Context(), site, req.PatternCode, req.Date)
}

func (s *Server) declareOneOff(r *http.Request, site string, req createShiftRequest) (views.ShiftView, error) {
	if req.Code == "" {
		return views.ShiftView{}, errInvalidShiftRequest
	}
	return s.Service.DeclareShift(r.Context(), usecases.DeclareShiftCmd{
		Site: site, Code: req.Code, Date: req.Date, Window: usecases.WindowInput{Start: req.Start, End: req.End}, Breaks: toBreakInputs(req.Breaks),
	})
}

// handleScheduleRange is POST /sites/{site}/shift-patterns/{code}/schedulings (ScheduleRange).
func (s *Server) handleScheduleRange(w http.ResponseWriter, r *http.Request) {
	site, code, ok := patternTarget(w, r)
	if !ok {
		return
	}
	var req scheduleRangeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Service.ScheduleRange(r.Context(), site, code, req.From, req.To)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, rangeBody{Created: toShiftBodies(v.Created), Skipped: nonNilStrings(v.Skipped)})
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// handleGetShift is GET /scheduled-shifts/{id} (GetShift).
func (s *Server) handleGetShift(w http.ResponseWriter, r *http.Request) {
	id, err := pathShiftID(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Service.GetShift(r.Context(), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toShiftBody(v))
}

// handleRescheduleShift is POST /scheduled-shifts/{id}/reschedules (RescheduleShift).
func (s *Server) handleRescheduleShift(w http.ResponseWriter, r *http.Request) {
	id, err := pathShiftID(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req rescheduleRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Service.RescheduleShift(r.Context(), id, usecases.WindowInput{Start: req.Start, End: req.End}, toBreakInputs(req.Breaks))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toShiftBody(v))
}

// handleCancelShift is POST /scheduled-shifts/{id}/cancellations (CancelShift).
func (s *Server) handleCancelShift(w http.ResponseWriter, r *http.Request) {
	id, err := pathShiftID(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req cancelRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Service.CancelShift(r.Context(), id, req.Reason)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toShiftBody(v))
}

// handleListShifts is GET /sites/{site}/scheduled-shifts (ListShifts): from, to, code, status,
// limit and cursor, keyset paged.
func (s *Server) handleListShifts(w http.ResponseWriter, r *http.Request) {
	site, err := pathSite(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	q, err := shiftQuery(r, site)
	if err != nil {
		writeError(w, r, err)
		return
	}
	page, err := s.Service.ListShifts(r.Context(), q)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, shiftPageBody{Items: toShiftBodies(page.Items), NextCursor: page.NextCursor})
}

// shiftQuery reads the query string of a listing. Dates are checked here, before the use case.
func shiftQuery(r *http.Request, site string) (usecases.ShiftQuery, error) {
	q := usecases.ShiftQuery{Site: site}
	if name := unknownParam(r, "from", "to", "code", "status", "limit", "cursor"); name != "" {
		return q, errUnknownQuery(name)
	}
	var err error
	if q.From, err = queryDate(r, "from"); err != nil {
		return q, err
	}
	if q.To, err = queryDate(r, "to"); err != nil {
		return q, err
	}
	if q.Code, err = singleQuery(r, "code"); err != nil {
		return q, err
	}
	if q.Status, err = singleQuery(r, "status"); err != nil {
		return q, err
	}
	if q.Cursor, err = singleQuery(r, "cursor"); err != nil {
		return q, err
	}
	q.Limit, err = queryLimit(r)
	return q, err
}

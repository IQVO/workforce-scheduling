package http

import (
	"net/http"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// openScheduleRequest is the body of POST /sites/{site}/work-schedules: the first and the last day of the period.
type openScheduleRequest struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// assignRequest is the body of POST .../assignments. intended_path is optional.
type assignRequest struct {
	AssociateID      string `json:"associate_id"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
	IntendedPath     string `json:"intended_path"`
}

// unassignRequest is the body of POST .../unassignments.
type unassignRequest struct {
	AssociateID      string `json:"associate_id"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
}

// pathScheduleDay reads {from} or {to}: a calendar day written YYYY-MM-DD.
func pathScheduleDay(r *http.Request, name string) (string, error) {
	raw, err := pathParam(r, name)
	if err != nil {
		return "", err
	}
	if _, err := shared.ParseLocalDate(raw); err != nil {
		return "", invalidPath(name, shared.ErrInvalidLocalDate)
	}
	return raw, nil
}

// pathSchedule reads {site}, {from} and {to} of a schedule route.
func pathSchedule(r *http.Request) (usecases.ScheduleRef, error) {
	site, err := pathRulesSite(r)
	if err != nil {
		return usecases.ScheduleRef{}, err
	}
	from, err := pathScheduleDay(r, "from")
	if err != nil {
		return usecases.ScheduleRef{}, err
	}
	to, err := pathScheduleDay(r, "to")
	if err != nil {
		return usecases.ScheduleRef{}, err
	}
	return usecases.ScheduleRef{Site: site, From: from, To: to}, nil
}

// handleOpenSchedule is POST /sites/{site}/work-schedules (OpenSchedule): a draft for a period of 1 to 42 days.
func (s *Server) handleOpenSchedule(w http.ResponseWriter, r *http.Request) {
	site, err := pathRulesSite(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req openScheduleRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Schedules.OpenSchedule(r.Context(), usecases.ScheduleRef{Site: site, From: req.From, To: req.To})
	if err != nil {
		writeError(w, r, err)
		return
	}
	created(w, scheduleLocation(v.Site, v.From, v.To), toScheduleBody(v))
}

// handleGetSchedule is GET /sites/{site}/work-schedules/{from}/{to} (GetSchedule).
func (s *Server) handleGetSchedule(w http.ResponseWriter, r *http.Request) {
	ref, err := pathSchedule(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Schedules.GetSchedule(r.Context(), ref)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toScheduleDetailBody(v))
}

// handleListSchedules is GET /work-schedules (ListSchedules): site and status narrow it, keyset paged.
func (s *Server) handleListSchedules(w http.ResponseWriter, r *http.Request) {
	if name := unknownParam(r, "site", "status", "limit", "cursor"); name != "" {
		writeError(w, r, errUnknownQuery(name))
		return
	}
	var q usecases.ScheduleQuery
	var err error
	for name, dst := range map[string]*string{"site": &q.Site, "status": &q.Status, "cursor": &q.Cursor} {
		if *dst, err = singleQuery(r, name); err != nil {
			writeError(w, r, err)
			return
		}
	}
	if q.Site != "" {
		if err := exactSite(q.Site); err != nil {
			writeError(w, r, invalidQuery("site", "must be a canonical site code"))
			return
		}
	}
	if q.Limit, err = queryLimit(r); err != nil {
		writeError(w, r, err)
		return
	}
	page, err := s.Schedules.ListSchedules(r.Context(), q)
	if err != nil {
		writeError(w, r, err)
		return
	}
	items := make([]scheduleBody, 0, len(page.Items))
	for _, v := range page.Items {
		items = append(items, toScheduleBody(v))
	}
	writeJSON(w, http.StatusOK, schedulePageBody{Items: items, NextCursor: page.NextCursor})
}

// handleAssignAssociate is POST .../assignments (AssignAssociate): 201 with the assignment.
func (s *Server) handleAssignAssociate(w http.ResponseWriter, r *http.Request) {
	ref, err := pathSchedule(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req assignRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if err = exactAssociate(req.AssociateID); err == nil && req.IntendedPath != "" {
		err = exactQualification(req.IntendedPath)
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Schedules.AssignAssociate(r.Context(), usecases.AssignCmd{
		ScheduleRef: ref, AssociateId: req.AssociateID, ScheduledShiftId: req.ScheduledShiftID, IntendedPath: req.IntendedPath,
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	created(w, scheduleLocation(ref.Site, ref.From, ref.To), assignedBody{assignmentBody: toAssignmentBody(v.AssignmentView), ScheduleVersion: v.ScheduleVersion})
}

// handleUnassignAssociate is POST .../unassignments (UnassignAssociate): 200 with the schedule.
func (s *Server) handleUnassignAssociate(w http.ResponseWriter, r *http.Request) {
	ref, err := pathSchedule(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req unassignRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if err := exactAssociate(req.AssociateID); err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Schedules.UnassignAssociate(r.Context(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: req.AssociateID, ScheduledShiftId: req.ScheduledShiftID})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toScheduleBody(v))
}

// handlePublishSchedule is POST .../publications (PublishSchedule): 200 with the schedule; all or nothing.
func (s *Server) handlePublishSchedule(w http.ResponseWriter, r *http.Request) {
	ref, err := pathSchedule(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Schedules.PublishSchedule(r.Context(), ref)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toScheduleBody(v))
}

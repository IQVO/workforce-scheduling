package http

import (
	"net/http"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// requestTimeOffRequest is the body of POST /sites/{site}/time-off-requests: the associate, the reason code and the window,
// written as dates in a zone (from_date, to_date, zone) or as two instants (from, to), never both.
type requestTimeOffRequest struct {
	AssociateID string `json:"associate_id"`
	ReasonCode  string `json:"reason_code"`
	FromDate    string `json:"from_date"`
	ToDate      string `json:"to_date"`
	Zone        string `json:"zone"`
	From        string `json:"from"`
	To          string `json:"to"`
}

// pathTimeOffID reads {id}: a canonical lower-case version 7 uuid.
func pathTimeOffID(r *http.Request) (string, error) {
	raw, err := pathParam(r, "id")
	if err != nil {
		return "", err
	}
	if _, err := timeoff.NewId(raw); err != nil {
		return "", invalidPath("id", err)
	}
	return raw, nil
}

// handleRequestTimeOff is POST /sites/{site}/time-off-requests (RequestTimeOff): 201 with the request in the state REQUESTED.
func (s *Server) handleRequestTimeOff(w http.ResponseWriter, r *http.Request) {
	site, err := pathRulesSite(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req requestTimeOffRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if err := exactAssociate(req.AssociateID); err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.TimeOff.RequestTimeOff(r.Context(), usecases.RequestTimeOffCmd{
		Site: site, AssociateId: req.AssociateID, Reason: req.ReasonCode, Zone: req.Zone, FromDate: req.FromDate, ToDate: req.ToDate, Start: req.From, End: req.To,
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	created(w, timeOffLocation(v.Id), toTimeOffBody(v))
}

// handleGetTimeOff is GET /time-off-requests/{id} (GetTimeOff).
func (s *Server) handleGetTimeOff(w http.ResponseWriter, r *http.Request) {
	id, err := pathTimeOffID(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.TimeOff.GetTimeOff(r.Context(), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toTimeOffBody(v))
}

// handleListTimeOff is GET /time-off-requests (ListTimeOff): site, associate_id, state and the span from..to narrow it, keyset
// paged in the byte order of (site, associate_id, id).
func (s *Server) handleListTimeOff(w http.ResponseWriter, r *http.Request) {
	if name := unknownParam(r, "site", "associate_id", "state", "from", "to", "limit", "cursor"); name != "" {
		writeError(w, r, errUnknownQuery(name))
		return
	}
	var q usecases.TimeOffQuery
	var err error
	for name, dst := range map[string]*string{"site": &q.Site, "associate_id": &q.AssociateId, "state": &q.State, "from": &q.From, "to": &q.To, "cursor": &q.Cursor} {
		if *dst, err = singleQuery(r, name); err != nil {
			writeError(w, r, err)
			return
		}
	}
	if err := exactFilters(q); err != nil {
		writeError(w, r, err)
		return
	}
	if q.Limit, err = queryLimit(r); err != nil {
		writeError(w, r, err)
		return
	}
	page, err := s.TimeOff.ListTimeOff(r.Context(), q)
	if err != nil {
		writeError(w, r, err)
		return
	}
	items := make([]timeOffBody, 0, len(page.Items))
	for _, v := range page.Items {
		items = append(items, toTimeOffBody(v))
	}
	writeJSON(w, http.StatusOK, timeOffPageBody{Items: items, NextCursor: page.NextCursor})
}

// exactFilters refuses a site or an associate that is not canonical: the filters compare exactly, never trimmed.
func exactFilters(q usecases.TimeOffQuery) error {
	if q.Site != "" && exactSite(q.Site) != nil {
		return invalidQuery("site", "must be a canonical site code")
	}
	if q.AssociateId != "" && exactAssociate(q.AssociateId) != nil {
		return invalidQuery("associate_id", "must be a canonical associate id")
	}
	return nil
}

// decide is the handler of a decision on a request: the id of the path, no body (one that is sent is not read), the use
// case, 200 with the request.
func (s *Server) decide(w http.ResponseWriter, r *http.Request, run func(id string) (timeOffBody, error)) {
	id, err := pathTimeOffID(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	body, err := run(id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, body)
}

// handleApproveTimeOff is POST /time-off-requests/{id}/approvals (ApproveTimeOff): 200 with the approved request, or 409
// `time-off-overlaps-schedule` naming the assignments of published schedules inside the window.
func (s *Server) handleApproveTimeOff(w http.ResponseWriter, r *http.Request) {
	s.decide(w, r, func(id string) (timeOffBody, error) {
		v, err := s.TimeOff.ApproveTimeOff(r.Context(), id)
		return toTimeOffBody(v), err
	})
}

// handleDeclineTimeOff is POST /time-off-requests/{id}/declinations (DeclineTimeOff): 200 with the declined request.
func (s *Server) handleDeclineTimeOff(w http.ResponseWriter, r *http.Request) {
	s.decide(w, r, func(id string) (timeOffBody, error) {
		v, err := s.TimeOff.DeclineTimeOff(r.Context(), id)
		return toTimeOffBody(v), err
	})
}

// handleCancelTimeOff is POST /time-off-requests/{id}/cancellations (CancelTimeOff): 200 with the cancelled request.
func (s *Server) handleCancelTimeOff(w http.ResponseWriter, r *http.Request) {
	s.decide(w, r, func(id string) (timeOffBody, error) {
		v, err := s.TimeOff.CancelTimeOff(r.Context(), id)
		return toTimeOffBody(v), err
	})
}

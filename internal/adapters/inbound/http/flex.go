package http

import (
	"net/http"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// openFlexOfferRequest is the body of POST /sites/{site}/flex-offers: the scheduled shift and the path, VET or VTO, the heads, the
// window as two RFC 3339 instants (whole minutes, the closing excluded) and the reason code of the kind's list.
type openFlexOfferRequest struct {
	ScheduledShiftID string `json:"scheduled_shift_id"`
	Path             string `json:"path"`
	Kind             string `json:"kind"`
	HeadsOffered     int    `json:"heads_offered"`
	OpensAt          string `json:"opens_at"`
	ClosesAt         string `json:"closes_at"`
	ReasonCode       string `json:"reason_code"`
}

// acceptFlexOfferRequest is the body of POST /flex-offers/{id}/acceptances: the associate who takes a head.
type acceptFlexOfferRequest struct {
	AssociateID string `json:"associate_id"`
}

// pathFlexID reads {id}: a canonical lower-case version 7 uuid.
func pathFlexID(r *http.Request) (string, error) {
	raw, err := pathParam(r, "id")
	if err != nil {
		return "", err
	}
	if _, err := flex.NewId(raw); err != nil {
		return "", invalidPath("id", err)
	}
	return raw, nil
}

// handleOpenFlexOffer is POST /sites/{site}/flex-offers (OpenFlexOffer): 201 with the offer, OPEN at version 1.
func (s *Server) handleOpenFlexOffer(w http.ResponseWriter, r *http.Request) {
	site, err := pathRulesSite(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req openFlexOfferRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Flex.OpenFlexOffer(r.Context(), usecases.OpenFlexOfferCmd{
		Site: site, ScheduledShiftId: req.ScheduledShiftID, Path: req.Path, Kind: req.Kind, Heads: req.HeadsOffered, OpensAt: req.OpensAt, ClosesAt: req.ClosesAt, Reason: req.ReasonCode,
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	created(w, flexLocation(v.Id), toFlexBody(v))
}

// handleGetFlexOffer is GET /flex-offers/{id} (GetFlexOffer).
func (s *Server) handleGetFlexOffer(w http.ResponseWriter, r *http.Request) {
	id, err := pathFlexID(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Flex.GetFlexOffer(r.Context(), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toFlexDetailBody(v))
}

// handleListFlexOffers is GET /flex-offers (ListFlexOffers): site, scheduled_shift_id, path, kind and state narrow it, keyset
// paged in the byte order of (site, scheduled_shift_id, path, id).
func (s *Server) handleListFlexOffers(w http.ResponseWriter, r *http.Request) {
	if name := unknownParam(r, "site", "scheduled_shift_id", "path", "kind", "state", "limit", "cursor"); name != "" {
		writeError(w, r, errUnknownQuery(name))
		return
	}
	var q usecases.FlexQuery
	var err error
	for name, dst := range map[string]*string{"site": &q.Site, "scheduled_shift_id": &q.ScheduledShiftId, "path": &q.Path, "kind": &q.Kind, "state": &q.State, "cursor": &q.Cursor} {
		if *dst, err = singleQuery(r, name); err != nil {
			writeError(w, r, err)
			return
		}
	}
	if err := exactFlexFilters(q); err != nil {
		writeError(w, r, err)
		return
	}
	if q.Limit, err = queryLimit(r); err != nil {
		writeError(w, r, err)
		return
	}
	page, err := s.Flex.ListFlexOffers(r.Context(), q)
	if err != nil {
		writeError(w, r, err)
		return
	}
	items := make([]flexOfferBody, 0, len(page.Items))
	for _, v := range page.Items {
		items = append(items, toFlexBody(v))
	}
	writeJSON(w, http.StatusOK, flexPageBody{Items: items, NextCursor: page.NextCursor})
}

// handleAcceptFlexOffer is POST /flex-offers/{id}/acceptances (AcceptFlexOffer): 201 with the offer when the associate took a
// head, 200 when the associate held one already (a replay: nothing changed). A VET acceptance that breaks a rule of an assignment
// is that rule's 422 and a VTO acceptance by an associate who is not scheduled there is 409 `associate-not-scheduled`.
func (s *Server) handleAcceptFlexOffer(w http.ResponseWriter, r *http.Request) {
	id, err := pathFlexID(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req acceptFlexOfferRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if err := exactAssociate(req.AssociateID); err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Flex.AcceptFlexOffer(r.Context(), id, req.AssociateID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	body := flexAcceptedBody{flexOfferDetailBody: toFlexDetailBody(v.FlexOfferDetailView), Replayed: v.Replayed}
	if v.Replayed {
		writeJSON(w, http.StatusOK, body)
		return
	}
	created(w, flexLocation(v.Id), body)
}

// handleCloseFlexOffer is POST /flex-offers/{id}/closures (CloseFlexOffer): 200 with the offer, CLOSED with reason WITHDRAWN (or
// WINDOW_ENDED once its window is over). The request takes no body: one that is sent is not read.
func (s *Server) handleCloseFlexOffer(w http.ResponseWriter, r *http.Request) {
	id, err := pathFlexID(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Flex.CloseFlexOffer(r.Context(), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toFlexDetailBody(v))
}

// exactFlexFilters refuses a filter that is not canonical: they compare exactly, never trimmed, and a value no offer can hold is a
// 400 of the query, not a refusal of the domain.
func exactFlexFilters(q usecases.FlexQuery) error {
	if q.Site != "" && exactSite(q.Site) != nil {
		return invalidQuery("site", "must be a canonical site code")
	}
	if q.ScheduledShiftId != "" {
		if _, err := shared.NewScheduledShiftId(q.ScheduledShiftId); err != nil {
			return invalidQuery("scheduled_shift_id", "must be a canonical lower-case version 7 uuid")
		}
	}
	if q.Path != "" {
		if _, err := shared.NewQualificationName(q.Path); err != nil {
			return invalidQuery("path", "must be a canonical process path")
		}
	}
	return nil
}

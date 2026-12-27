package http

import (
	"net/http"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// proposeRequest is the body of POST /sites/{site}/schedule-proposals: the first and the last day of the window and, when it
// narrows the proposal, the paths. The days are the site's local days, as everywhere in the roster.
type proposeRequest struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Paths []string `json:"paths"`
}

// handleProposeSchedule is POST /sites/{site}/schedule-proposals (Propose): 200 with the proposal. It is not wrapped by the
// Idempotency-Key middleware: it reads and writes nothing, so a repeat is the same question asked again.
func (s *Server) handleProposeSchedule(w http.ResponseWriter, r *http.Request) {
	site, err := pathRulesSite(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req proposeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	for _, p := range req.Paths {
		if err := exactQualification(p); err != nil {
			writeError(w, r, err)
			return
		}
	}
	v, err := s.Proposals.Propose(r.Context(), usecases.ProposalCmd{Site: site, From: req.From, To: req.To, Paths: req.Paths})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toProposalBody(v))
}

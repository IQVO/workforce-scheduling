package http

import (
	"net/http"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// proposalQuery reads the query of GET /sites/{site}/schedule-proposals: the first and the last day of the window (the site's
// local days, as everywhere in the roster), each once, and the paths that narrow it, `path` repeated. The days and the paths are
// written exactly here and judged by the use case, which owns the bounds.
func proposalQuery(r *http.Request) (from, to string, paths []string, err error) {
	if name := unknownParam(r, "from", "to", "path"); name != "" {
		return "", "", nil, errUnknownQuery(name)
	}
	if from, err = singleQuery(r, "from"); err != nil {
		return "", "", nil, err
	}
	if to, err = singleQuery(r, "to"); err != nil {
		return "", "", nil, err
	}
	paths = r.URL.Query()["path"]
	for _, p := range paths {
		if err := exactQualification(p); err != nil {
			return "", "", nil, err
		}
	}
	return from, to, paths, nil
}

// handleProposeSchedule is GET /sites/{site}/schedule-proposals (Propose): 200 with the proposal. A proposal reads and writes
// nothing the caller could be asked to repeat or protect, so it is a safe GET: no body, no Idempotency-Key, no replay.
func (s *Server) handleProposeSchedule(w http.ResponseWriter, r *http.Request) {
	site, err := pathRulesSite(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	from, to, paths, err := proposalQuery(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Proposals.Propose(r.Context(), usecases.ProposalCmd{Site: site, From: from, To: to, Paths: paths})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toProposalBody(v))
}

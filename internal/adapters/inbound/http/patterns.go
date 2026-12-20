package http

import (
	"net/http"
	"net/url"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

func patternLocation(site, code string) string {
	return "/sites/" + url.PathEscape(site) + "/shift-patterns/" + url.PathEscape(code)
}

// handleDefinePattern is POST /sites/{site}/shift-patterns (DefinePattern).
func (s *Server) handleDefinePattern(w http.ResponseWriter, r *http.Request) {
	site, err := pathSite(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req definePatternRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Service.DefinePattern(r.Context(), usecases.DefinePatternCmd{Site: site, Code: req.Code, PatternSpec: req.spec()})
	if err != nil {
		writeError(w, r, err)
		return
	}
	created(w, patternLocation(v.Site, v.Code), toPatternBody(v))
}

// handleRedefinePattern is PUT /sites/{site}/shift-patterns/{code} (RedefinePattern): a full
// replace of every definable field.
func (s *Server) handleRedefinePattern(w http.ResponseWriter, r *http.Request) {
	site, code, ok := patternTarget(w, r)
	if !ok {
		return
	}
	var req patternSpecRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Service.RedefinePattern(r.Context(), usecases.RedefinePatternCmd{Site: site, Code: code, PatternSpec: req.spec()})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toPatternBody(v))
}

// handleRetirePattern is POST /sites/{site}/shift-patterns/{code}/retirements (RetirePattern). The
// request has no body.
func (s *Server) handleRetirePattern(w http.ResponseWriter, r *http.Request) {
	site, code, ok := patternTarget(w, r)
	if !ok {
		return
	}
	v, err := s.Service.RetirePattern(r.Context(), site, code)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toPatternBody(v))
}

// handleGetPattern is GET /sites/{site}/shift-patterns/{code} (GetPattern).
func (s *Server) handleGetPattern(w http.ResponseWriter, r *http.Request) {
	site, code, ok := patternTarget(w, r)
	if !ok {
		return
	}
	v, err := s.Service.GetPattern(r.Context(), site, code)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toPatternBody(v))
}

// handleListPatterns is GET /sites/{site}/shift-patterns (ListPatterns).
func (s *Server) handleListPatterns(w http.ResponseWriter, r *http.Request) {
	site, err := pathSite(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if name := unknownParam(r, "include_retired"); name != "" {
		writeError(w, r, errUnknownQuery(name))
		return
	}
	include, err := queryBool(r, "include_retired")
	if err != nil {
		writeError(w, r, err)
		return
	}
	list, err := s.Service.ListPatterns(r.Context(), site, include)
	if err != nil {
		writeError(w, r, err)
		return
	}
	out := patternListBody{Items: make([]patternBody, 0, len(list))}
	for _, v := range list {
		out.Items = append(out.Items, toPatternBody(v))
	}
	writeJSON(w, http.StatusOK, out)
}

// patternTarget reads and validates {site} and {code}; ok is false once the problem was written.
func patternTarget(w http.ResponseWriter, r *http.Request) (site, code string, ok bool) {
	site, err := pathSite(r)
	if err != nil {
		writeError(w, r, err)
		return "", "", false
	}
	code, err = pathCode(r)
	if err != nil {
		writeError(w, r, err)
		return "", "", false
	}
	return site, code, true
}

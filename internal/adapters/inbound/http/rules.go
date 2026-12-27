package http

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
)

func rulesLocation(site string) string { return "/sites/" + url.PathEscape(site) + "/work-rules" }

// workRulesBody is the work rule policy of a site as the API answers it: the five values, the version and
// the two instants in UTC.
type workRulesBody struct {
	Site               string `json:"site"`
	MaxShiftMinutes    int    `json:"max_shift_minutes"`
	MinRestMinutes     int    `json:"min_rest_minutes"`
	MaxWeeklyMinutes   int    `json:"max_weekly_minutes"`
	MaxConsecutiveDays int    `json:"max_consecutive_days"`
	PublishNoticeDays  int    `json:"publish_notice_days"`
	// RegularShiftMinutes is null when the site defines none.
	RegularShiftMinutes *int   `json:"regular_shift_minutes"`
	Version             int64  `json:"version"`
	DefinedAt           string `json:"defined_at"`
	UpdatedAt           string `json:"updated_at"`
}

// workRulesPageBody is one page of a listing: {items, nextCursor}, the fleet's only collection shape.
type workRulesPageBody struct {
	Items      []workRulesBody `json:"items"`
	NextCursor string          `json:"nextCursor,omitempty"`
}

func toWorkRulesBody(v views.WorkRulesView) workRulesBody {
	return workRulesBody{
		Site: v.Site, MaxShiftMinutes: v.MaxShiftMinutes, MinRestMinutes: v.MinRestMinutes, MaxWeeklyMinutes: v.MaxWeeklyMinutes,
		MaxConsecutiveDays: v.MaxConsecutiveDays, PublishNoticeDays: v.PublishNoticeDays, RegularShiftMinutes: optionalMinutes(v.RegularShiftMinutes),
		Version: v.Version, DefinedAt: v.DefinedAt, UpdatedAt: v.UpdatedAt,
	}
}

// optionalMinutes is a number the site may not define: zero is none, which the API answers as null.
func optionalMinutes(v int) *int {
	if v == 0 {
		return nil
	}
	return &v
}

// setWorkRulesRequest is the body of PUT /sites/{site}/work-rules. Every value is a pointer: 0 is a valid
// minimum rest and a valid notice, so a body that leaves one out is refused, not read as 0.
type setWorkRulesRequest struct {
	MaxShiftMinutes    *int `json:"max_shift_minutes"`
	MinRestMinutes     *int `json:"min_rest_minutes"`
	MaxWeeklyMinutes   *int `json:"max_weekly_minutes"`
	MaxConsecutiveDays *int `json:"max_consecutive_days"`
	PublishNoticeDays  *int `json:"publish_notice_days"`
	// RegularShiftMinutes is optional: absent or null leaves the site without one (a full replace clears it). An explicit 0 is
	// refused, as it is no regular shift.
	RegularShiftMinutes *int `json:"regular_shift_minutes"`
}

// cmd reads the request into a command for the site. Every value the body leaves out is named in one
// rules.Violations, so the caller learns all of them at once.
func (r setWorkRulesRequest) cmd(site string) (usecases.SetWorkRulesCmd, error) {
	var missing rules.Violations
	need := func(v *int, field string, err error) int {
		if v == nil {
			missing = append(missing, fmt.Errorf("%w: %s is required", err, field))
			return 0
		}
		return *v
	}
	cmd := usecases.SetWorkRulesCmd{
		Site:               site,
		MaxShiftMinutes:    need(r.MaxShiftMinutes, "max_shift_minutes", rules.ErrInvalidMaxShiftMinutes),
		MinRestMinutes:     need(r.MinRestMinutes, "min_rest_minutes", rules.ErrInvalidMinRestMinutes),
		MaxWeeklyMinutes:   need(r.MaxWeeklyMinutes, "max_weekly_minutes", rules.ErrInvalidMaxWeeklyMinutes),
		MaxConsecutiveDays: need(r.MaxConsecutiveDays, "max_consecutive_days", rules.ErrInvalidMaxConsecutiveDays),
		PublishNoticeDays:  need(r.PublishNoticeDays, "publish_notice_days", rules.ErrInvalidPublishNoticeDays),
	}
	if r.RegularShiftMinutes != nil {
		cmd.RegularShiftMinutes = *r.RegularShiftMinutes
		if cmd.RegularShiftMinutes == 0 { // zero is the aggregate's "none": a body that names a regular shift names a real one
			missing = append(missing, fmt.Errorf("%w: regular_shift_minutes is omitted or null for none, never 0", rules.ErrInvalidRegularShiftMinutes))
		}
	}
	if len(missing) > 0 {
		return usecases.SetWorkRulesCmd{}, missing
	}
	return cmd, nil
}

// pathRulesSite reads {site} of a work rule route: the decoded value, written exactly (no surrounding
// whitespace, no U+FFFD).
func pathRulesSite(r *http.Request) (string, error) {
	raw, err := pathParam(r, "site")
	if err != nil {
		return "", err
	}
	if err := exactSite(raw); err != nil {
		return "", invalidPath("site", err)
	}
	return raw, nil
}

// handleSetWorkRules is PUT /sites/{site}/work-rules (SetWorkRules): a full replace of the five values;
// 201 when the site had no policy, 200 when it had one.
func (s *Server) handleSetWorkRules(w http.ResponseWriter, r *http.Request) {
	site, err := pathRulesSite(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req setWorkRulesRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	cmd, err := req.cmd(site)
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, wasCreated, err := s.Rules.SetWorkRules(r.Context(), cmd)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if wasCreated {
		created(w, rulesLocation(v.Site), toWorkRulesBody(v))
		return
	}
	writeJSON(w, http.StatusOK, toWorkRulesBody(v))
}

// handleGetWorkRules is GET /sites/{site}/work-rules (GetWorkRules).
func (s *Server) handleGetWorkRules(w http.ResponseWriter, r *http.Request) {
	site, err := pathRulesSite(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	v, err := s.Rules.GetWorkRules(r.Context(), site)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toWorkRulesBody(v))
}

// handleListWorkRules is GET /work-rules (ListWorkRules): limit and cursor, keyset paged by site.
func (s *Server) handleListWorkRules(w http.ResponseWriter, r *http.Request) {
	if name := unknownParam(r, "limit", "cursor"); name != "" {
		writeError(w, r, errUnknownQuery(name))
		return
	}
	var q usecases.RulesQuery
	var err error
	if q.Cursor, err = singleQuery(r, "cursor"); err != nil {
		writeError(w, r, err)
		return
	}
	if q.Limit, err = queryLimit(r); err != nil {
		writeError(w, r, err)
		return
	}
	page, err := s.Rules.ListWorkRules(r.Context(), q)
	if err != nil {
		writeError(w, r, err)
		return
	}
	items := make([]workRulesBody, 0, len(page.Items))
	for _, v := range page.Items {
		items = append(items, toWorkRulesBody(v))
	}
	writeJSON(w, http.StatusOK, workRulesPageBody{Items: items, NextCursor: page.NextCursor})
}

package http

import "github.com/claudioed/workforce-scheduling/internal/application/views"

// coverageBody is the coverage of one (scheduled shift, path) as the API answers it. required_version is 0 while no
// plan names the key; updated_at is an RFC 3339 instant in UTC.
type coverageBody struct {
	Site             string `json:"site"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
	PathID           string `json:"path_id"`
	RequiredHeads    int    `json:"required_heads"`
	RequiredVersion  int64  `json:"required_version"`
	PublishedHeads   int    `json:"published_heads"`
	DraftHeads       int    `json:"draft_heads"`
	GapHeads         int    `json:"gap_heads"`
	SiteMismatch     bool   `json:"site_mismatch"`
	ShiftCancelled   bool   `json:"shift_cancelled"`
	Version          int64  `json:"version"`
	UpdatedAt        string `json:"updated_at"`
}

// coveragePageBody is one page of the listing: {items, nextCursor}, the fleet's only collection shape.
type coveragePageBody struct {
	Items      []coverageBody `json:"items"`
	NextCursor string         `json:"nextCursor,omitempty"`
}

// unmatchedPlanBody is a stored labour plan that names no scheduled shift; shift_start is left out when the plan has none.
type unmatchedPlanBody struct {
	Site         string  `json:"site"`
	ShiftID      string  `json:"shift_id"`
	PathID       string  `json:"path_id"`
	PlannedHeads int     `json:"planned_heads"`
	Hours        float64 `json:"hours"`
	ShiftStart   string  `json:"shift_start,omitempty"`
	HeadsSource  string  `json:"heads_source"`
	Version      int64   `json:"version"`
}

// unmatchedPageBody is one page of the unmatched plans with the count of all of them.
type unmatchedPageBody struct {
	Count      int                 `json:"count"`
	Items      []unmatchedPlanBody `json:"items"`
	NextCursor string              `json:"nextCursor,omitempty"`
}

func toCoverageBody(v views.CoverageView) coverageBody {
	return coverageBody{
		Site: v.Site, ScheduledShiftID: v.ScheduledShiftId, PathID: v.PathId, RequiredHeads: v.RequiredHeads, RequiredVersion: v.RequiredVersion,
		PublishedHeads: v.PublishedHeads, DraftHeads: v.DraftHeads, GapHeads: v.GapHeads, SiteMismatch: v.SiteMismatch, ShiftCancelled: v.ShiftCancelled, Version: v.Version, UpdatedAt: v.UpdatedAt,
	}
}

func toCoveragePageBody(p views.CoveragePage) coveragePageBody {
	out := coveragePageBody{Items: make([]coverageBody, 0, len(p.Items)), NextCursor: p.NextCursor}
	for _, v := range p.Items {
		out.Items = append(out.Items, toCoverageBody(v))
	}
	return out
}

func toUnmatchedPageBody(p views.UnmatchedPage) unmatchedPageBody {
	out := unmatchedPageBody{Count: p.Count, Items: make([]unmatchedPlanBody, 0, len(p.Items)), NextCursor: p.NextCursor}
	for _, v := range p.Items {
		out.Items = append(out.Items, unmatchedPlanBody{
			Site: v.Site, ShiftID: v.ShiftId, PathID: v.PathId, PlannedHeads: v.PlannedHeads, Hours: v.Hours, ShiftStart: v.ShiftStart,
			HeadsSource: v.HeadsSource, Version: v.Version,
		})
	}
	return out
}

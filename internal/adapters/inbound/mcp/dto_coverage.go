package mcp

import "github.com/claudioed/workforce-scheduling/internal/application/views"

type coverageOut struct {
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

type unmatchedPlanOut struct {
	Site         string  `json:"site"`
	ShiftID      string  `json:"shift_id"`
	PathID       string  `json:"path_id"`
	PlannedHeads int     `json:"planned_heads"`
	Hours        float64 `json:"hours"`
	ShiftStart   string  `json:"shift_start,omitempty"`
	HeadsSource  string  `json:"heads_source"`
	Version      int64   `json:"version"`
}

type unmatchedPageOut struct {
	Count      int                `json:"count"`
	Items      []unmatchedPlanOut `json:"items"`
	NextCursor string             `json:"nextCursor,omitempty"`
}

func toCoverage(v views.CoverageView) coverageOut {
	return coverageOut{
		Site: v.Site, ScheduledShiftID: v.ScheduledShiftId, PathID: v.PathId, RequiredHeads: v.RequiredHeads, RequiredVersion: v.RequiredVersion,
		PublishedHeads: v.PublishedHeads, DraftHeads: v.DraftHeads, GapHeads: v.GapHeads, SiteMismatch: v.SiteMismatch,
		ShiftCancelled: v.ShiftCancelled, Version: v.Version, UpdatedAt: v.UpdatedAt,
	}
}

func coveragePage(p views.CoveragePage) pageOut[coverageOut] {
	items := make([]coverageOut, 0, len(p.Items))
	for _, v := range p.Items {
		items = append(items, toCoverage(v))
	}
	return pageOut[coverageOut]{Items: items, NextCursor: p.NextCursor}
}

func unmatchedPage(p views.UnmatchedPage) unmatchedPageOut {
	out := unmatchedPageOut{Count: p.Count, Items: make([]unmatchedPlanOut, 0, len(p.Items)), NextCursor: p.NextCursor}
	for _, v := range p.Items {
		out.Items = append(out.Items, unmatchedPlanOut{
			Site: v.Site, ShiftID: v.ShiftId, PathID: v.PathId, PlannedHeads: v.PlannedHeads, Hours: v.Hours,
			ShiftStart: v.ShiftStart, HeadsSource: v.HeadsSource, Version: v.Version,
		})
	}
	return out
}

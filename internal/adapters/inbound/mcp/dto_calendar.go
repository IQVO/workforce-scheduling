package mcp

import "github.com/claudioed/workforce-scheduling/internal/application/views"

// The answers of the tools are the bodies of the REST API (apis/openapi.yaml), field for field, so an agent and a client
// of the REST API read one vocabulary. A struct of this package is the tool boundary: no domain type crosses it.

// pageOut is the ONLY collection answer of a list tool: the items (never null) and the opaque cursor of the next page,
// absent on the last one. A cursor read from a REST page works here and the other way round.
type pageOut[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"nextCursor,omitempty"`
}

type breakOut struct {
	OffsetMinutes int  `json:"offset_minutes"`
	Minutes       int  `json:"minutes"`
	Paid          bool `json:"paid"`
}

type patternOut struct {
	Site            string     `json:"site"`
	Code            string     `json:"code"`
	Name            string     `json:"name"`
	Zone            string     `json:"zone"`
	Weekdays        []string   `json:"weekdays"`
	Start           string     `json:"start"`
	End             string     `json:"end"`
	CrossesMidnight bool       `json:"crosses_midnight"`
	Breaks          []breakOut `json:"breaks"`
	Status          string     `json:"status"`
	Version         int64      `json:"version"`
}

type shiftOut struct {
	ScheduledShiftID string     `json:"scheduled_shift_id"`
	Site             string     `json:"site"`
	Date             string     `json:"date"`
	Code             string     `json:"code"`
	Start            string     `json:"start"`
	End              string     `json:"end"`
	Breaks           []breakOut `json:"breaks"`
	Status           string     `json:"status"`
	CancelReason     string     `json:"cancel_reason,omitempty"`
	PatternVersion   int64      `json:"pattern_version,omitempty"`
	Version          int64      `json:"version"`
}

func breaksOut(in []views.BreakView) []breakOut {
	out := make([]breakOut, 0, len(in))
	for _, b := range in {
		out = append(out, breakOut{OffsetMinutes: b.OffsetMinutes, Minutes: b.Minutes, Paid: b.Paid})
	}
	return out
}

func toPattern(v views.PatternView) patternOut {
	weekdays := v.Weekdays
	if weekdays == nil {
		weekdays = []string{}
	}
	return patternOut{
		Site: v.Site, Code: v.Code, Name: v.Name, Zone: v.Zone, Weekdays: weekdays, Start: v.Start, End: v.End,
		CrossesMidnight: v.CrossesMidnight, Breaks: breaksOut(v.Breaks), Status: v.Status, Version: v.Version,
	}
}

func toShift(v views.ShiftView) shiftOut {
	return shiftOut{
		ScheduledShiftID: v.Id, Site: v.Site, Date: v.Date, Code: v.Code, Start: v.Start, End: v.End, Breaks: breaksOut(v.Breaks),
		Status: v.Status, CancelReason: v.CancelReason, PatternVersion: v.PatternVersion, Version: v.Version,
	}
}

func shiftPage(p views.ShiftPage) pageOut[shiftOut] {
	items := make([]shiftOut, 0, len(p.Items))
	for _, v := range p.Items {
		items = append(items, toShift(v))
	}
	return pageOut[shiftOut]{Items: items, NextCursor: p.NextCursor}
}

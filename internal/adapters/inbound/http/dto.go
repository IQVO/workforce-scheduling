package http

import (
	"net/http"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

// breakBody is one planned break; offset_minutes counts from the shift start.
type breakBody struct {
	OffsetMinutes int  `json:"offset_minutes"`
	Minutes       int  `json:"minutes"`
	Paid          bool `json:"paid"`
}

// patternBody is a shift pattern as the API answers it.
type patternBody struct {
	Site            string      `json:"site"`
	Code            string      `json:"code"`
	Name            string      `json:"name"`
	Zone            string      `json:"zone"`
	Weekdays        []string    `json:"weekdays"`
	Start           string      `json:"start"`
	End             string      `json:"end"`
	CrossesMidnight bool        `json:"crosses_midnight"`
	Breaks          []breakBody `json:"breaks"`
	Status          string      `json:"status"`
	Version         int64       `json:"version"`
}

// shiftBody is a scheduled shift as the API answers it. cancel_reason and pattern_version are left
// out when the shift is not cancelled and when it belongs to no pattern.
type shiftBody struct {
	ScheduledShiftID string      `json:"scheduled_shift_id"`
	Site             string      `json:"site"`
	Date             string      `json:"date"`
	Code             string      `json:"code"`
	Start            string      `json:"start"`
	End              string      `json:"end"`
	Breaks           []breakBody `json:"breaks"`
	Status           string      `json:"status"`
	CancelReason     string      `json:"cancel_reason,omitempty"`
	PatternVersion   int64       `json:"pattern_version,omitempty"`
	Version          int64       `json:"version"`
}

// shiftPageBody is one page of a listing: {items, nextCursor}, the fleet's only collection shape.
type shiftPageBody struct {
	Items      []shiftBody `json:"items"`
	NextCursor string      `json:"nextCursor,omitempty"`
}

// patternListBody lists the patterns of a site; a site holds few, so the list is not paged.
type patternListBody struct {
	Items []patternBody `json:"items"`
}

// rangeBody is the outcome of scheduling a pattern over a range of dates.
type rangeBody struct {
	Created []shiftBody `json:"created"`
	Skipped []string    `json:"skipped"`
}

func toBreakBodies(in []views.BreakView) []breakBody {
	out := make([]breakBody, 0, len(in))
	for _, b := range in {
		out = append(out, breakBody{OffsetMinutes: b.OffsetMinutes, Minutes: b.Minutes, Paid: b.Paid})
	}
	return out
}

func toPatternBody(v views.PatternView) patternBody {
	weekdays := v.Weekdays
	if weekdays == nil {
		weekdays = []string{}
	}
	return patternBody{
		Site: v.Site, Code: v.Code, Name: v.Name, Zone: v.Zone, Weekdays: weekdays, Start: v.Start, End: v.End,
		CrossesMidnight: v.CrossesMidnight, Breaks: toBreakBodies(v.Breaks), Status: v.Status, Version: v.Version,
	}
}

func toShiftBody(v views.ShiftView) shiftBody {
	return shiftBody{
		ScheduledShiftID: v.Id, Site: v.Site, Date: v.Date, Code: v.Code, Start: v.Start, End: v.End, Breaks: toBreakBodies(v.Breaks),
		Status: v.Status, CancelReason: v.CancelReason, PatternVersion: v.PatternVersion, Version: v.Version,
	}
}

func toShiftBodies(in []views.ShiftView) []shiftBody {
	out := make([]shiftBody, 0, len(in))
	for _, v := range in {
		out = append(out, toShiftBody(v))
	}
	return out
}

// patternSpecRequest is the definable part of a pattern, shared by define and redefine.
type patternSpecRequest struct {
	Name            string         `json:"name"`
	Zone            string         `json:"zone"`
	Weekdays        []string       `json:"weekdays"`
	Start           string         `json:"start"`
	End             string         `json:"end"`
	CrossesMidnight bool           `json:"crosses_midnight"`
	Breaks          []breakRequest `json:"breaks"`
}

type breakRequest struct {
	OffsetMinutes int  `json:"offset_minutes"`
	Minutes       int  `json:"minutes"`
	Paid          bool `json:"paid"`
}

// definePatternRequest is the body of POST /sites/{site}/shift-patterns.
type definePatternRequest struct {
	Code string `json:"code"`
	patternSpecRequest
}

// scheduleRangeRequest is the body of POST /sites/{site}/shift-patterns/{code}/schedulings.
type scheduleRangeRequest struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// createShiftRequest is the body of POST /sites/{site}/scheduled-shifts: with pattern_code it
// schedules the pattern's occurrence on the date; without it the shift is a one-off and code, start
// and end say what it is.
type createShiftRequest struct {
	PatternCode string         `json:"pattern_code"`
	Code        string         `json:"code"`
	Date        string         `json:"date"`
	Start       string         `json:"start"`
	End         string         `json:"end"`
	Breaks      []breakRequest `json:"breaks"`
}

// rescheduleRequest is the body of POST /scheduled-shifts/{id}/reschedules.
type rescheduleRequest struct {
	Start  string         `json:"start"`
	End    string         `json:"end"`
	Breaks []breakRequest `json:"breaks"`
}

// cancelRequest is the body of POST /scheduled-shifts/{id}/cancellations.
type cancelRequest struct {
	Reason string `json:"reason"`
}

func toBreakInputs(in []breakRequest) []usecases.BreakInput {
	out := make([]usecases.BreakInput, 0, len(in))
	for _, b := range in {
		out = append(out, usecases.BreakInput{OffsetMinutes: b.OffsetMinutes, Minutes: b.Minutes, Paid: b.Paid})
	}
	return out
}

func (p patternSpecRequest) spec() usecases.PatternSpec {
	return usecases.PatternSpec{
		Name: p.Name, Zone: p.Zone, Weekdays: p.Weekdays, Start: p.Start, End: p.End,
		CrossesMidnight: p.CrossesMidnight, Breaks: toBreakInputs(p.Breaks),
	}
}

// created answers 201 with a Location.
func created(w http.ResponseWriter, location string, body any) {
	w.Header().Set("Location", location)
	writeJSON(w, http.StatusCreated, body)
}

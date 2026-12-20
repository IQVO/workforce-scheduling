package usecases

import (
	"strings"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

func toBreakViews(in []calendar.PlannedBreak) []views.BreakView {
	out := make([]views.BreakView, 0, len(in))
	for _, b := range in {
		out = append(out, views.BreakView{OffsetMinutes: b.OffsetMinutes, Minutes: b.Minutes, Paid: b.Paid})
	}
	return out
}

func toPatternView(p *calendar.ShiftPattern) views.PatternView {
	days := make([]string, 0, len(p.Weekdays()))
	for _, d := range p.Weekdays() {
		days = append(days, strings.ToUpper(d.String()))
	}
	return views.PatternView{
		Site: p.Site().String(), Code: p.Code().String(), Name: p.Name(), Zone: p.Zone(), Weekdays: days,
		Start: p.Start().String(), End: p.End().String(), CrossesMidnight: p.CrossesMidnight(),
		Breaks: toBreakViews(p.Breaks()), Status: string(p.Status()), Version: int64(p.Version()),
	}
}

func toShiftView(s *calendar.ScheduledShift) views.ShiftView {
	w := s.Window()
	return views.ShiftView{
		Id: s.Id().String(), Site: s.Site().String(), Date: s.Date().String(), Code: s.Code().String(),
		Start: w.Start.Format(time.RFC3339), End: w.End.Format(time.RFC3339), Breaks: toBreakViews(s.Breaks()),
		Status: string(s.Status()), CancelReason: s.CancelReason().String(),
		PatternVersion: int64(s.PatternVersion()), Version: int64(s.Version()),
	}
}

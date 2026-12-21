package events

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// The payloads (`data`) are the stable facts of the event, in snake_case. Instants are RFC 3339
// with the offset the shift stores; the date is the local date of the site, YYYY-MM-DD. They carry
// no person: the calendar knows none.

// plannedBreakData is one planned break of a scheduled shift.
type plannedBreakData struct {
	OffsetMinutes int  `json:"offset_minutes"`
	Minutes       int  `json:"minutes"`
	Paid          bool `json:"paid"`
}

// shiftScheduledData is the payload of ShiftScheduled: the full current state of the shift, with
// the version a consumer keeps the highest of.
type shiftScheduledData struct {
	ScheduledShiftID string             `json:"scheduled_shift_id"`
	Site             string             `json:"site"`
	ShiftDate        string             `json:"shift_date"`
	ShiftCode        string             `json:"shift_code"`
	StartsAt         string             `json:"starts_at"`
	EndsAt           string             `json:"ends_at"`
	Breaks           []plannedBreakData `json:"breaks"`
	PatternVersion   int64              `json:"pattern_version"`
	Version          int64              `json:"version"`
}

// shiftCancelledData is the payload of ShiftCancelled.
type shiftCancelledData struct {
	ScheduledShiftID string `json:"scheduled_shift_id"`
	Site             string `json:"site"`
	ShiftDate        string `json:"shift_date"`
	ShiftCode        string `json:"shift_code"`
	ReasonCode       string `json:"reason_code"`
	Version          int64  `json:"version"`
}

func scheduledData(v calendar.ShiftScheduled) shiftScheduledData {
	breaks := make([]plannedBreakData, len(v.Breaks))
	for i, b := range v.Breaks {
		breaks[i] = plannedBreakData{OffsetMinutes: b.OffsetMinutes, Minutes: b.Minutes, Paid: b.Paid}
	}
	return shiftScheduledData{
		ScheduledShiftID: v.ScheduledShiftId.String(), Site: v.Site.String(), ShiftDate: v.Date.String(), ShiftCode: v.Code.String(),
		StartsAt: v.Start.Format(time.RFC3339), EndsAt: v.End.Format(time.RFC3339), Breaks: breaks,
		PatternVersion: int64(v.PatternVersion), Version: int64(v.Version),
	}
}

func cancelledData(v calendar.ShiftCancelled) shiftCancelledData {
	return shiftCancelledData{
		ScheduledShiftID: v.ScheduledShiftId.String(), Site: v.Site.String(), ShiftDate: v.Date.String(), ShiftCode: v.Code.String(),
		ReasonCode: v.Reason.String(), Version: int64(v.Version),
	}
}

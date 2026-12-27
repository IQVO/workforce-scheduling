package http

import (
	"math"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
)

// The bodies of the reports are aggregates: no field of any of them names an associate (TestNoReportBodyOrSpecPropertyNamesAnAssociate).

// reportPageBody is one page of a report: {items, nextCursor}, the fleet's only collection shape.
type reportPageBody[B any] struct {
	Items      []B    `json:"items"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// share is a rate as the API answers it: a number in [0,1], or null when its denominator is zero.
func share(v float64, ok bool) *float64 {
	if !ok || math.IsNaN(v) {
		return nil
	}
	return &v
}

type coverageRowBody struct {
	ShiftDate      string   `json:"shift_date"`
	PathID         string   `json:"path_id"`
	RequiredHeads  int      `json:"required_heads"`
	ScheduledHeads int      `json:"scheduled_heads"`
	CountedHeads   int      `json:"counted_heads"`
	GapHeads       int      `json:"gap_heads"`
	SurplusHeads   int      `json:"surplus_heads"`
	Coverage       *float64 `json:"coverage"`
	GapAlerts      int      `json:"gap_alerts"`
}

func toCoverageRowBody(r kpi.CoverageRow) coverageRowBody {
	v, ok := r.Coverage()
	return coverageRowBody{ShiftDate: r.Date.String(), PathID: r.Path.String(), RequiredHeads: r.Required, ScheduledHeads: r.Published,
		CountedHeads: r.Counted, GapHeads: r.Gap(), SurplusHeads: r.Surplus(), Coverage: share(v, ok), GapAlerts: r.GapAlerts}
}

type coverageTotalsBody struct {
	RequiredHeads  int      `json:"required_heads"`
	ScheduledHeads int      `json:"scheduled_heads"`
	CountedHeads   int      `json:"counted_heads"`
	GapHeads       int      `json:"gap_heads"`
	SurplusHeads   int      `json:"surplus_heads"`
	Coverage       *float64 `json:"coverage"`
	GapAlerts      int      `json:"gap_alerts"`
}

type stabilityRowBody struct {
	WeekStart   string `json:"week_start"`
	LateAdded   int    `json:"late_added"`
	LateRemoved int    `json:"late_removed"`
	LateChanges int    `json:"late_changes"`
}

func toStabilityRowBody(r kpi.StabilityRow) stabilityRowBody {
	return stabilityRowBody{WeekStart: r.Week.String(), LateAdded: r.Added, LateRemoved: r.Removed, LateChanges: r.LateChanges()}
}

type stabilityTotalsBody struct {
	LateAdded   int `json:"late_added"`
	LateRemoved int `json:"late_removed"`
	LateChanges int `json:"late_changes"`
}

type adherenceRowBody struct {
	ShiftDate      string   `json:"shift_date"`
	ShiftCode      string   `json:"shift_code"`
	ScheduledHeads int      `json:"scheduled_heads"`
	NoShows        int      `json:"no_shows"`
	LateStarts     int      `json:"late_starts"`
	NoShowRate     *float64 `json:"no_show_rate"`
	LateRate       *float64 `json:"late_rate"`
	MissRate       *float64 `json:"miss_rate"`
}

func toAdherenceRowBody(r kpi.AdherenceRow) adherenceRowBody {
	ns, nsOK := r.NoShowRate()
	lt, ltOK := r.LateRate()
	ms, msOK := r.MissRate()
	return adherenceRowBody{ShiftDate: r.Date.String(), ShiftCode: r.Shift.String(), ScheduledHeads: r.Heads, NoShows: r.NoShows, LateStarts: r.Late,
		NoShowRate: share(ns, nsOK), LateRate: share(lt, ltOK), MissRate: share(ms, msOK)}
}

type adherenceTotalsBody struct {
	ScheduledHeads int      `json:"scheduled_heads"`
	NoShows        int      `json:"no_shows"`
	LateStarts     int      `json:"late_starts"`
	NoShowRate     *float64 `json:"no_show_rate"`
	LateRate       *float64 `json:"late_rate"`
	MissRate       *float64 `json:"miss_rate"`
}

type flexBody struct {
	VetOffersOpened       int      `json:"vet_offers_opened"`
	VetOffersFilled       int      `json:"vet_offers_filled"`
	VetFillRate           *float64 `json:"vet_fill_rate"`
	VetEndedHeadsOffered  int      `json:"vet_ended_heads_offered"`
	VetEndedHeadsAccepted int      `json:"vet_ended_heads_accepted"`
	VetHeadFillRate       *float64 `json:"vet_head_fill_rate"`
	VtoOffersOpened       int      `json:"vto_offers_opened"`
	VtoHeadsOffered       int      `json:"vto_heads_offered"`
	VtoHeadsAccepted      int      `json:"vto_heads_accepted"`
	VtoUptake             *float64 `json:"vto_uptake"`
}

func toFlexFigures(r kpi.FlexRow) flexBody {
	fill, fillOK := r.VetFillRate()
	head, headOK := r.VetHeadFillRate()
	vto, vtoOK := r.VtoUptake()
	return flexBody{VetOffersOpened: r.VetOpened, VetOffersFilled: r.VetFilled, VetFillRate: share(fill, fillOK),
		VetEndedHeadsOffered: r.VetEndedHeadsOffered, VetEndedHeadsAccepted: r.VetEndedHeadsAccepted, VetHeadFillRate: share(head, headOK),
		VtoOffersOpened: r.VtoOpened, VtoHeadsOffered: r.VtoHeadsOffered, VtoHeadsAccepted: r.VtoHeadsAccepted, VtoUptake: share(vto, vtoOK)}
}

// flexRowBody is a flex report row: the day and the figures of the offers of its shifts.
type flexRowBody struct {
	ShiftDate string `json:"shift_date"`
	flexBody
}

func toFlexRowBody(r kpi.FlexRow) flexRowBody {
	return flexRowBody{ShiftDate: r.Date.String(), flexBody: toFlexFigures(r)}
}

// overtimeFigures are the overtime of a day, a week or a window: heads and minutes of the scheduled assignments, never a person.
type overtimeFigures struct {
	ScheduledHeads        int      `json:"scheduled_heads"`
	ScheduledMinutes      int      `json:"scheduled_minutes"`
	OvertimeMinutes       int      `json:"overtime_minutes"`
	HeadsWithoutThreshold int      `json:"heads_without_threshold"`
	OvertimeShare         *float64 `json:"overtime_share"`
}

func toOvertimeFigures(heads, scheduled, overtime, uncounted int, v float64, ok bool) overtimeFigures {
	return overtimeFigures{ScheduledHeads: heads, ScheduledMinutes: scheduled, OvertimeMinutes: overtime, HeadsWithoutThreshold: uncounted, OvertimeShare: share(v, ok)}
}

type overtimeDayBody struct {
	ShiftDate string `json:"shift_date"`
	overtimeFigures
}

type overtimeWeekBody struct {
	WeekStart string `json:"week_start"`
	overtimeFigures
}

func rowFigures(r kpi.OvertimeRow) overtimeFigures {
	v, ok := r.Share()
	return toOvertimeFigures(r.Heads, r.ScheduledMinutes, r.OvertimeMinutes, r.UncountedHeads, v, ok)
}

func toOvertimeDayBody(r kpi.OvertimeRow) overtimeDayBody {
	return overtimeDayBody{ShiftDate: r.Date.String(), overtimeFigures: rowFigures(r)}
}

func toOvertimeWeekBody(r kpi.OvertimeRow) overtimeWeekBody {
	return overtimeWeekBody{WeekStart: r.Date.String(), overtimeFigures: rowFigures(r)}
}

// overtimeBody is the overtime of the summary: its figures, whether it is available for the site, how many sites it covers (the
// summary is of one site: 1, or 0 when the site defines no regular shift) and, when it is not, why and which field is missing.
type overtimeBody struct {
	Available     bool    `json:"available"`
	SitesIncluded int     `json:"sites_included"`
	Reason        *string `json:"reason"`
	MissingField  *string `json:"missing_field"`
	overtimeFigures
}

func toOvertimeBody(t kpi.OvertimeTotals, definedNow bool) overtimeBody {
	a := t.Availability(definedNow)
	v, ok := t.Share()
	body := overtimeBody{Available: a.Available, SitesIncluded: a.SitesIncluded, overtimeFigures: toOvertimeFigures(t.Heads, t.ScheduledMinutes, t.OvertimeMinutes, t.UncountedHeads, v, ok)}
	if !a.Available {
		body.Reason, body.MissingField = &a.Reason, &a.MissingField
	}
	return body
}

type summaryBody struct {
	Site      string              `json:"site"`
	From      string              `json:"from"`
	To        string              `json:"to"`
	AsOf      string              `json:"as_of"`
	Coverage  coverageTotalsBody  `json:"coverage"`
	Stability stabilityTotalsBody `json:"stability"`
	Adherence adherenceTotalsBody `json:"adherence"`
	Flex      flexBody            `json:"flex"`
	Overtime  overtimeBody        `json:"overtime"`
}

func toSummaryBody(s usecases.KPISummary) summaryBody {
	t := s.Summary
	cov, covOK := t.Coverage.Coverage()
	ns, nsOK := t.Adherence.NoShowRate()
	lt, ltOK := t.Adherence.LateRate()
	ms, msOK := t.Adherence.MissRate()
	return summaryBody{
		Site: t.Site.String(), From: t.Window.From.String(), To: t.Window.To.String(), AsOf: s.AsOf.UTC().Format(time.RFC3339),
		Coverage: coverageTotalsBody{RequiredHeads: t.Coverage.Required, ScheduledHeads: t.Coverage.Published, CountedHeads: t.Coverage.Counted,
			GapHeads: t.Coverage.Gap(), SurplusHeads: t.Coverage.Surplus(), Coverage: share(cov, covOK), GapAlerts: t.Coverage.GapAlerts},
		Stability: stabilityTotalsBody{LateAdded: t.Stability.Added, LateRemoved: t.Stability.Removed, LateChanges: t.Stability.LateChanges()},
		Adherence: adherenceTotalsBody{ScheduledHeads: t.Adherence.Heads, NoShows: t.Adherence.NoShows, LateStarts: t.Adherence.Late,
			NoShowRate: share(ns, nsOK), LateRate: share(lt, ltOK), MissRate: share(ms, msOK)},
		Flex:     toFlexFigures(t.Flex.FlexRow),
		Overtime: toOvertimeBody(t.Overtime, t.RegularDefined),
	}
}

type freshnessBody struct {
	LastEventAt *string  `json:"last_event_at"`
	LagSeconds  *float64 `json:"lag_seconds"`
}

func toFreshnessBody(f usecases.KPIFreshness) freshnessBody {
	if !f.Known {
		return freshnessBody{}
	}
	at := f.LastEventAt.UTC().Format(time.RFC3339)
	lag := f.Lag.Seconds()
	return freshnessBody{LastEventAt: &at, LagSeconds: &lag}
}

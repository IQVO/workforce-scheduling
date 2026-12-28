package a2a

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

func attendanceStatusSkill() a2a.AgentSkill {
	return a2a.AgentSkill{
		ID:   skillAttendanceStatus,
		Name: "Attendance status of a site",
		Description: "Read who missed their shift and who is away at one site. Answers the adherence rows of the site (one per assignment of a published roster: " +
			"status pending, on_time, late, no_show, early_leave or cancelled, with minutesLate and minutesEarly, in the order of their key) with a count per " +
			"status, and its time off requests (REQUESTED, APPROVED, DECLINED or CANCELLED, a reason code, the window), each list cut at limit (optional, 1 to " +
			"50, default 20) with a hasMore flag. associateId (optional) narrows both to one associate; from and to (optional, YYYY-MM-DD) bound the shift " +
			"dates of the adherence rows; adherenceStatus and timeOffState (optional) narrow each family to one status. timeOffId (optional, alone) answers " +
			"that one request. Read only: it changes nothing and ranks nothing, and adherence is a report, never an input of a roster.",
		Tags:       []string{"workforce", "attendance", "adherence", "time-off", "read", "authority:L1"},
		InputModes: []string{contentTypeJSON},
		Examples: []string{
			`{"skill":"attendance_status","arguments":{"site":"WH1"}}`,
			`{"skill":"attendance_status","arguments":{"site":"WH1","adherenceStatus":"no_show","from":"2026-12-28","to":"2027-01-03","limit":10}}`,
			`{"skill":"attendance_status","arguments":{"site":"WH1","associateId":"EMP-1042","timeOffState":"APPROVED"}}`,
			`{"skill":"attendance_status","arguments":{"timeOffId":"0194f3c2-7b1a-7c3e-8a5d-000000000001"}}`,
		},
	}
}

// attendanceStatusArgs are the arguments of attendance_status.
type attendanceStatusArgs struct {
	Site            string `json:"site"`
	AssociateID     string `json:"associateId"`
	From            string `json:"from"`
	To              string `json:"to"`
	AdherenceStatus string `json:"adherenceStatus"`
	TimeOffState    string `json:"timeOffState"`
	TimeOffID       string `json:"timeOffId"`
	Limit           *int   `json:"limit"`
}

// attendanceResult is what attendance_status hands the dispatcher: the status of a site, or the one request asked for.
type attendanceResult struct {
	status  *attendanceStatus
	request *timeOffView
	summary string
}

func (a attendanceStatusArgs) validate() *problem {
	if a.TimeOffID != "" {
		if strings.TrimSpace(a.TimeOffID) == "" {
			return problemInvalidArgument("timeOffId must not be blank")
		}
		if a.Site != "" || a.AssociateID != "" || a.From != "" || a.To != "" || a.AdherenceStatus != "" || a.TimeOffState != "" || a.Limit != nil {
			return problemInvalidArgument("timeOffId answers one request and is given alone")
		}
		return longArgument("timeOffId", a.TimeOffID)
	}
	if strings.TrimSpace(a.Site) == "" {
		return problemInvalidArgument("site is required")
	}
	for name, v := range map[string]string{
		"site": a.Site, "associateId": a.AssociateID, "from": a.From, "to": a.To, "adherenceStatus": a.AdherenceStatus, "timeOffState": a.TimeOffState,
	} {
		if p := longArgument(name, v); p != nil {
			return p
		}
	}
	return nil
}

// attendanceStatus answers attendance_status over the reads of the adherence and the time off requests.
func (d Deps) attendanceStatus(ctx context.Context, rawArgs json.RawMessage) (attendanceResult, *problem) {
	var args attendanceStatusArgs
	if p := decodeArguments(rawArgs, &args); p != nil {
		return attendanceResult{}, p
	}
	if p := args.validate(); p != nil {
		return attendanceResult{}, p
	}
	if args.TimeOffID != "" {
		return d.oneRequest(ctx, args.TimeOffID)
	}
	limit, p := pageSize(args.Limit)
	if p != nil {
		return attendanceResult{}, p
	}
	rows, err := d.Reads.ListAdherence(ctx, usecases.AdherenceQuery{
		Site: args.Site, AssociateId: args.AssociateID, Status: args.AdherenceStatus, From: args.From, To: args.To, Limit: limit,
	})
	if err != nil {
		return attendanceResult{}, problemFromUseCase(ctx, err)
	}
	requests, err := d.Reads.ListTimeOff(ctx, usecases.TimeOffQuery{Site: args.Site, AssociateId: args.AssociateID, State: args.TimeOffState, Limit: limit})
	if err != nil {
		return attendanceResult{}, problemFromUseCase(ctx, err)
	}
	out := attendanceStatus{Site: args.Site, AdherenceHasMore: rows.NextCursor != "", TimeOff: toTimeOffs(requests.Items), TimeOffHasMore: requests.NextCursor != ""}
	out.Adherence, out.AdherenceByStatus = toAdherenceRows(rows.Items)
	return attendanceResult{status: &out, summary: out.describe()}, nil
}

func (d Deps) oneRequest(ctx context.Context, id string) (attendanceResult, *problem) {
	v, err := d.Reads.GetTimeOff(ctx, id)
	if err != nil {
		return attendanceResult{}, problemFromUseCase(ctx, err)
	}
	request := toTimeOff(v)
	return attendanceResult{request: &request, summary: request.describe()}, nil
}

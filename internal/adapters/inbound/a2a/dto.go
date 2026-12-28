package a2a

import (
	"fmt"
	"sort"
	"strings"

	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

// skillDTO is the union of the skill result DTOs. A2A parts are machine-readable JSON; each skill fills its own field and
// summary, keeping the envelope flat and versioned as one contract.
type skillDTO struct {
	CoverageStatus   *coverageStatus   `json:"coverageStatus,omitempty"`
	FlexOffer        *flexOfferDetail  `json:"flexOffer,omitempty"`
	AttendanceStatus *attendanceStatus `json:"attendanceStatus,omitempty"`
	TimeOffRequest   *timeOffView      `json:"timeOffRequest,omitempty"`
	summary          string
}

// Summary is the human-readable one-liner for the reply's text part.
func (s skillDTO) Summary() string { return s.summary }

// envelope is the structured payload of every skill answer: exactly one of Data (a skill DTO) or Problem (why there is no
// result), plus the skill id the answer belongs to.
type envelope struct {
	Skill   string   `json:"skill"`
	Data    skillDTO `json:"data,omitempty"`
	Problem *problem `json:"problem,omitempty"`
}

// maxAssignments bounds the assignments of a roster one answer lists: a schedule holds up to 5000, and the full roster is the
// REST read of GET /sites/{site}/work-schedules/{from}/{to}.
const maxAssignments = 100

// coverageStatus is the DTO of coverage_status: the roster of one period (when asked), the coverage rows that miss heads and
// the flex offers open at the site, each list cut at the limit with a flag that says there is more.
type coverageStatus struct {
	Site                  string          `json:"site"`
	Schedule              *scheduleView   `json:"schedule,omitempty"`
	OpenGaps              []coverageRow   `json:"openGaps"`
	OpenGapsHasMore       bool            `json:"openGapsHasMore"`
	OpenFlexOffers        []flexOfferView `json:"openFlexOffers"`
	OpenFlexOffersHasMore bool            `json:"openFlexOffersHasMore"`
}

type scheduleView struct {
	Site                 string           `json:"site"`
	From                 string           `json:"from"`
	To                   string           `json:"to"`
	Status               string           `json:"status"`
	Version              int64            `json:"version"`
	AssignmentCount      int              `json:"assignmentCount"`
	LateChanges          int              `json:"lateChanges"`
	CancelledAssignments int              `json:"cancelledAssignments"`
	OpenedAt             string           `json:"openedAt"`
	UpdatedAt            string           `json:"updatedAt"`
	PublishedAt          string           `json:"publishedAt,omitempty"`
	Assignments          []assignmentView `json:"assignments"`
	AssignmentsTruncated bool             `json:"assignmentsTruncated"`
}

type assignmentView struct {
	AssociateID      string `json:"associateId"`
	ScheduledShiftID string `json:"scheduledShiftId"`
	IntendedPath     string `json:"intendedPath,omitempty"`
	ShiftDate        string `json:"shiftDate"`
	ShiftStart       string `json:"shiftStart"`
	ShiftEnd         string `json:"shiftEnd"`
}

type coverageRow struct {
	Site             string `json:"site"`
	ScheduledShiftID string `json:"scheduledShiftId"`
	PathID           string `json:"pathId"`
	RequiredHeads    int    `json:"requiredHeads"`
	PublishedHeads   int    `json:"publishedHeads"`
	DraftHeads       int    `json:"draftHeads"`
	GapHeads         int    `json:"gapHeads"`
	SiteMismatch     bool   `json:"siteMismatch"`
	ShiftCancelled   bool   `json:"shiftCancelled"`
	UpdatedAt        string `json:"updatedAt"`
}

type flexOfferView struct {
	ID               string `json:"id"`
	Site             string `json:"site"`
	ScheduledShiftID string `json:"scheduledShiftId"`
	Path             string `json:"path"`
	Kind             string `json:"kind"`
	HeadsOffered     int    `json:"headsOffered"`
	HeadsAccepted    int    `json:"headsAccepted"`
	OpensAt          string `json:"opensAt"`
	ClosesAt         string `json:"closesAt"`
	ReasonCode       string `json:"reasonCode"`
	State            string `json:"state"`
	CloseReason      string `json:"closeReason,omitempty"`
	Expired          bool   `json:"expired"`
	UpdatedAt        string `json:"updatedAt"`
}

type flexOfferDetail struct {
	flexOfferView
	Acceptances []acceptanceView `json:"acceptances"`
}

type acceptanceView struct {
	AssociateID string `json:"associateId"`
	AcceptedAt  string `json:"acceptedAt"`
}

// attendanceStatus is the DTO of attendance_status: the adherence rows of the site (one per assignment of a published roster)
// with a count per status, and its time off requests.
type attendanceStatus struct {
	Site              string         `json:"site"`
	Adherence         []adherenceRow `json:"adherence"`
	AdherenceHasMore  bool           `json:"adherenceHasMore"`
	AdherenceByStatus map[string]int `json:"adherenceByStatus"`
	TimeOff           []timeOffView  `json:"timeOff"`
	TimeOffHasMore    bool           `json:"timeOffHasMore"`
}

type adherenceRow struct {
	Site             string `json:"site"`
	ScheduledShiftID string `json:"scheduledShiftId"`
	AssociateID      string `json:"associateId"`
	ShiftDate        string `json:"shiftDate"`
	ScheduledStart   string `json:"scheduledStart"`
	ScheduledEnd     string `json:"scheduledEnd"`
	Status           string `json:"status"`
	StartedAt        string `json:"startedAt,omitempty"`
	EndedAt          string `json:"endedAt,omitempty"`
	MinutesLate      int    `json:"minutesLate"`
	MinutesEarly     int    `json:"minutesEarly"`
	ShiftCancelled   bool   `json:"shiftCancelled"`
	EvaluatedAt      string `json:"evaluatedAt"`
}

type timeOffView struct {
	ID          string `json:"id"`
	Site        string `json:"site"`
	AssociateID string `json:"associateId"`
	From        string `json:"from"`
	To          string `json:"to"`
	ReasonCode  string `json:"reasonCode"`
	State       string `json:"state"`
	RequestedAt string `json:"requestedAt"`
	ApprovedAt  string `json:"approvedAt,omitempty"`
	DeclinedAt  string `json:"declinedAt,omitempty"`
	CancelledAt string `json:"cancelledAt,omitempty"`
	UpdatedAt   string `json:"updatedAt"`
}

// --- mapping --------------------------------------------------------------------------------------------------------------

// toScheduleView maps a roster, cutting its assignments at maxAssignments and saying so; the count is of all of them.
func toScheduleView(v views.ScheduleDetailView) scheduleView {
	out := scheduleView{
		Site: v.Site, From: v.From, To: v.To, Status: v.Status, Version: v.Version, AssignmentCount: v.AssignmentCount, LateChanges: v.LateChanges,
		CancelledAssignments: v.CancelledAssignments, OpenedAt: v.OpenedAt, UpdatedAt: v.UpdatedAt, PublishedAt: v.PublishedAt,
		Assignments: make([]assignmentView, 0, min(len(v.Assignments), maxAssignments)), AssignmentsTruncated: len(v.Assignments) > maxAssignments,
	}
	for _, a := range v.Assignments[:min(len(v.Assignments), maxAssignments)] {
		out.Assignments = append(out.Assignments, assignmentView{
			AssociateID: a.AssociateId, ScheduledShiftID: a.ScheduledShiftId, IntendedPath: a.IntendedPath,
			ShiftDate: a.ShiftDate, ShiftStart: a.ShiftStart, ShiftEnd: a.ShiftEnd,
		})
	}
	return out
}

func toCoverageRows(items []views.CoverageView) []coverageRow {
	out := make([]coverageRow, 0, len(items))
	for _, c := range items {
		out = append(out, coverageRow{
			Site: c.Site, ScheduledShiftID: c.ScheduledShiftId, PathID: c.PathId, RequiredHeads: c.RequiredHeads, PublishedHeads: c.PublishedHeads,
			DraftHeads: c.DraftHeads, GapHeads: c.GapHeads, SiteMismatch: c.SiteMismatch, ShiftCancelled: c.ShiftCancelled, UpdatedAt: c.UpdatedAt,
		})
	}
	return out
}

func toFlexOffer(v views.FlexOfferView) flexOfferView {
	return flexOfferView{
		ID: v.Id, Site: v.Site, ScheduledShiftID: v.ShiftId, Path: v.Path, Kind: v.Kind, HeadsOffered: v.HeadsOffered, HeadsAccepted: v.HeadsAccepted,
		OpensAt: v.OpensAt, ClosesAt: v.ClosesAt, ReasonCode: v.ReasonCode, State: v.State, CloseReason: v.CloseReason, Expired: v.Expired, UpdatedAt: v.UpdatedAt,
	}
}

func toFlexOffers(items []views.FlexOfferView) []flexOfferView {
	out := make([]flexOfferView, 0, len(items))
	for _, o := range items {
		out = append(out, toFlexOffer(o))
	}
	return out
}

func toFlexDetail(v views.FlexOfferDetailView) flexOfferDetail {
	out := flexOfferDetail{flexOfferView: toFlexOffer(v.FlexOfferView), Acceptances: make([]acceptanceView, 0, len(v.Acceptances))}
	for _, a := range v.Acceptances {
		out.Acceptances = append(out.Acceptances, acceptanceView{AssociateID: a.AssociateId, AcceptedAt: a.AcceptedAt})
	}
	return out
}

func toAdherenceRows(items []views.AdherenceView) ([]adherenceRow, map[string]int) {
	out, by := make([]adherenceRow, 0, len(items)), map[string]int{}
	for _, a := range items {
		out = append(out, adherenceRow{
			Site: a.Site, ScheduledShiftID: a.ScheduledShiftId, AssociateID: a.AssociateId, ShiftDate: a.ShiftDate, ScheduledStart: a.ScheduledStart,
			ScheduledEnd: a.ScheduledEnd, Status: a.Status, StartedAt: a.StartedAt, EndedAt: a.EndedAt, MinutesLate: a.MinutesLate,
			MinutesEarly: a.MinutesEarly, ShiftCancelled: a.ShiftCancelled, EvaluatedAt: a.EvaluatedAt,
		})
		by[a.Status]++
	}
	return out, by
}

func toTimeOff(v views.TimeOffView) timeOffView {
	return timeOffView{
		ID: v.Id, Site: v.Site, AssociateID: v.AssociateId, From: v.From, To: v.To, ReasonCode: v.ReasonCode, State: v.State, RequestedAt: v.RequestedAt,
		ApprovedAt: v.ApprovedAt, DeclinedAt: v.DeclinedAt, CancelledAt: v.CancelledAt, UpdatedAt: v.UpdatedAt,
	}
}

func toTimeOffs(items []views.TimeOffView) []timeOffView {
	out := make([]timeOffView, 0, len(items))
	for _, r := range items {
		out = append(out, toTimeOff(r))
	}
	return out
}

// --- one-line summaries: counts and codes, never an associate or a shift --------------------------------------------------

// count renders n of a noun, with a plus when the list is cut: "1 open gap", "20+ open gaps".
func count(n int, hasMore bool, singular, plural string) string {
	noun, plus := plural, ""
	if n == 1 && !hasMore {
		noun = singular
	}
	if hasMore {
		plus = "+"
	}
	return fmt.Sprintf("%d%s %s", n, plus, noun)
}

func (c coverageStatus) describe() string {
	parts := []string{}
	if s := c.Schedule; s != nil {
		parts = append(parts, fmt.Sprintf("%s roster of %s (%s to %s)", s.Status, count(s.AssignmentCount, false, "assignment", "assignments"), s.From, s.To))
	}
	parts = append(parts,
		count(len(c.OpenGaps), c.OpenGapsHasMore, "open gap", "open gaps"),
		count(len(c.OpenFlexOffers), c.OpenFlexOffersHasMore, "open flex offer", "open flex offers"))
	return c.Site + ": " + strings.Join(parts, "; ")
}

func (f flexOfferDetail) describe() string {
	return fmt.Sprintf("flex offer %s (%s, %s): %d of %d heads taken", f.ID, f.Kind, f.State, f.HeadsAccepted, f.HeadsOffered)
}

func (a attendanceStatus) describe() string {
	statuses := make([]string, 0, len(a.AdherenceByStatus))
	for status := range a.AdherenceByStatus {
		statuses = append(statuses, status)
	}
	sort.Strings(statuses)
	by := make([]string, 0, len(statuses))
	for _, status := range statuses {
		by = append(by, fmt.Sprintf("%d %s", a.AdherenceByStatus[status], status))
	}
	rows := count(len(a.Adherence), a.AdherenceHasMore, "adherence row", "adherence rows")
	if len(by) > 0 {
		rows += " (" + strings.Join(by, ", ") + ")"
	}
	return a.Site + ": " + rows + "; " + count(len(a.TimeOff), a.TimeOffHasMore, "time off request", "time off requests")
}

func (t timeOffView) describe() string {
	return fmt.Sprintf("time off request %s (%s): %s from %s to %s", t.ID, t.ReasonCode, t.State, t.From, t.To)
}

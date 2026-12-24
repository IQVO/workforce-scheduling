package events

import (
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// schedulePublishedData is the payload of SchedulePublished: the roster that was published, its version and how many
// assignments it holds. It names no assignee: every assignment has its own AssociateScheduled event, at this version.
type schedulePublishedData struct {
	Site            string `json:"site"`
	From            string `json:"from"`
	To              string `json:"to"`
	Version         int64  `json:"version"`
	AssignmentCount int    `json:"assignment_count"`
	OccurredAt      string `json:"occurred_at"`
	// InitiatedBy is left out unless an agent published the schedule: REST never sets it.
	InitiatedBy *initiatedByData `json:"initiated_by,omitempty"`
}

// initiatedByData names the agent that caused a state change and the surface it came through.
type initiatedByData struct {
	Agent string `json:"agent"`
	Via   string `json:"via"`
}

// initiatedBy is the payload of an initiator, nil for none.
func initiatedBy(by shared.Initiator) *initiatedByData {
	if by.IsZero() {
		return nil
	}
	return &initiatedByData{Agent: by.Agent(), Via: string(by.Via())}
}

// associateScheduledData is the payload of AssociateScheduled and of AssociateUnscheduled: the schedule, the assignment,
// the window of the shift in UTC, whether the change came inside the notice days and the version of the schedule. The
// intended path is left out when there is none. An associate is an opaque id.
type associateScheduledData struct {
	Site             string `json:"site"`
	From             string `json:"from"`
	To               string `json:"to"`
	AssociateID      string `json:"associate_id"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
	IntendedPath     string `json:"intended_path,omitempty"`
	ShiftStart       string `json:"shift_start"`
	ShiftEnd         string `json:"shift_end"`
	Late             bool   `json:"late"`
	Version          int64  `json:"version"`
	OccurredAt       string `json:"occurred_at"`
}

// scheduleSubject is the CloudEvents subject and the Kafka key of SchedulePublished: site/from/to. A key that is not
// one is the empty subject, which the envelope refuses: an event of no schedule fails loudly.
func scheduleSubject(site shared.SiteCode, from, to shared.LocalDate) string {
	key := schedule.ScheduleKey{Site: site, From: from, To: to}
	if key.Validate() != nil {
		return ""
	}
	return key.String()
}

// assigneeSubject is the CloudEvents subject and the Kafka key of an assignment event: site/from/to/associate_id.
// The relay sends one row of a key per pass and keeps the order of a key, so the assignments of a roster, which a
// publication raises all at once and which no consumer needs in an order among themselves, must not share one key:
// they would leave the outbox one pass each. The events of one associate of one schedule (an assignment, its removal,
// the assignment again) share a key and stay in order, which is the order a consumer needs. The key is a partition key
// and a subject, not a reference to parse: a site code or an associate id may itself hold a slash, and a consumer reads
// the fields from the data.
func assigneeSubject(site shared.SiteCode, from, to shared.LocalDate, associate shared.AssociateId) string {
	prefix := scheduleSubject(site, from, to)
	if prefix == "" || !associate.Valid() {
		return ""
	}
	return prefix + "/" + associate.String()
}

// describeSchedule maps the events of the roster; any other event has no encoder.
func describeSchedule(ev schedule.Event) (shape, error) {
	switch v := ev.(type) {
	case schedule.SchedulePublished:
		return shape{entity: EntitySchedule, name: v.EventName(), subject: scheduleSubject(v.Site, v.From, v.To), at: v.OccurredAt, data: publishedData(v)}, nil
	case schedule.AssociateScheduled:
		return shape{entity: EntitySchedule, name: v.EventName(), subject: assigneeSubject(v.Site, v.From, v.To, v.AssociateId), at: v.OccurredAt, data: assigneeData(v)}, nil
	case schedule.AssociateUnscheduled:
		return shape{entity: EntitySchedule, name: v.EventName(), subject: assigneeSubject(v.Site, v.From, v.To, v.AssociateId), at: v.OccurredAt, data: assigneeData(schedule.AssociateScheduled(v))}, nil
	}
	return describeCoverage(ev)
}

func publishedData(v schedule.SchedulePublished) schedulePublishedData {
	return schedulePublishedData{
		Site: v.Site.String(), From: v.From.String(), To: v.To.String(), Version: int64(v.Version),
		AssignmentCount: v.AssignmentCount, OccurredAt: occurredAt(v.OccurredAt), InitiatedBy: initiatedBy(v.InitiatedBy),
	}
}

func assigneeData(v schedule.AssociateScheduled) associateScheduledData {
	return associateScheduledData{
		Site: v.Site.String(), From: v.From.String(), To: v.To.String(), AssociateID: v.AssociateId.String(),
		ScheduledShiftID: v.ScheduledShiftId.String(), IntendedPath: v.IntendedPath.String(),
		ShiftStart: occurredAt(v.ShiftStart), ShiftEnd: occurredAt(v.ShiftEnd), Late: v.Late,
		Version: int64(v.Version), OccurredAt: occurredAt(v.OccurredAt),
	}
}

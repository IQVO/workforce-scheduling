package events

import (
	"fmt"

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

// scheduleSubject is the CloudEvents subject and the Kafka key of every event of a schedule: site/from/to, so
// the events of one schedule, its amendments in order, stay on one partition. A key that is not one is the empty
// subject, which the envelope refuses: an event of no schedule fails loudly.
func scheduleSubject(site shared.SiteCode, from, to shared.LocalDate) string {
	key := schedule.ScheduleKey{Site: site, From: from, To: to}
	if key.Validate() != nil {
		return ""
	}
	return key.String()
}

// describeSchedule maps the events of the roster; any other event has no encoder.
func describeSchedule(ev schedule.Event) (shape, error) {
	switch v := ev.(type) {
	case schedule.SchedulePublished:
		return shape{entity: EntitySchedule, name: v.EventName(), subject: scheduleSubject(v.Site, v.From, v.To), at: v.OccurredAt, data: publishedData(v)}, nil
	case schedule.AssociateScheduled:
		return shape{entity: EntitySchedule, name: v.EventName(), subject: scheduleSubject(v.Site, v.From, v.To), at: v.OccurredAt, data: assigneeData(v)}, nil
	case schedule.AssociateUnscheduled:
		return shape{entity: EntitySchedule, name: v.EventName(), subject: scheduleSubject(v.Site, v.From, v.To), at: v.OccurredAt, data: assigneeData(schedule.AssociateScheduled(v))}, nil
	}
	return shape{}, fmt.Errorf("%w: %T", ErrNoEncoder, ev)
}

func publishedData(v schedule.SchedulePublished) schedulePublishedData {
	return schedulePublishedData{
		Site: v.Site.String(), From: v.From.String(), To: v.To.String(), Version: int64(v.Version),
		AssignmentCount: v.AssignmentCount, OccurredAt: occurredAt(v.OccurredAt),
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

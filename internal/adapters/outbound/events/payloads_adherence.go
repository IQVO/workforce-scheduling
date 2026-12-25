package events

import (
	"fmt"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// EntityAdherence is the entity segment of the `type` of the adherence events.
const EntityAdherence = "adherence"

// scheduleAdherenceMissedData is the payload of ScheduleAdherenceMissed: an assignment of a published roster whose
// associate came late or did not come, and the version of the adherence row, which a consumer keeps the highest of per
// (scheduled_shift_id, associate_id). The associate is an opaque id: no name, no wage, no score.
type scheduleAdherenceMissedData struct {
	Site             string `json:"site"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
	AssociateID      string `json:"associate_id"`
	Outcome          string `json:"outcome"`
	ScheduledStart   string `json:"scheduled_start"`
	MinutesLate      int    `json:"minutes_late"`
	Version          int64  `json:"version"`
	OccurredAt       string `json:"occurred_at"`
}

// adherenceSubject is the CloudEvents subject and the Kafka key of ScheduleAdherenceMissed:
// site/scheduled_shift_id/associate_id, one key per row, so the changes of one assignment stay in order. An event
// whose parts are not valid has no subject, which the envelope refuses: an event of no row fails loudly.
func adherenceSubject(v adherence.ScheduleAdherenceMissed) string {
	key := adherence.Key{Shift: v.ScheduledShiftId, Associate: v.Associate}
	if !v.Site.Valid() || !key.Valid() || !v.Outcome.Missed() {
		return ""
	}
	return v.Site.String() + "/" + v.ScheduledShiftId.String() + "/" + v.Associate.String()
}

// describeAdherence maps the events of the adherence read model; any other event has no encoder.
func describeAdherence(ev schedule.Event) (shape, error) {
	if v, ok := ev.(adherence.ScheduleAdherenceMissed); ok {
		return shape{entity: EntityAdherence, name: v.EventName(), subject: adherenceSubject(v), at: v.OccurredAt, data: adherenceMissedData(v)}, nil
	}
	return shape{}, fmt.Errorf("%w: %T", ErrNoEncoder, ev)
}

func adherenceMissedData(v adherence.ScheduleAdherenceMissed) scheduleAdherenceMissedData {
	return scheduleAdherenceMissedData{
		Site: v.Site.String(), ScheduledShiftID: v.ScheduledShiftId.String(), AssociateID: v.Associate.String(), Outcome: string(v.Outcome),
		ScheduledStart: occurredAt(v.ScheduledStart), MinutesLate: v.MinutesLate, Version: int64(v.Version), OccurredAt: occurredAt(v.OccurredAt),
	}
}

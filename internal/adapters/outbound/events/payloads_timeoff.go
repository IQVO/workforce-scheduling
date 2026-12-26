package events

import (
	"fmt"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// EntityTimeOff is the entity segment of the `type` of the time off events.
const EntityTimeOff = "timeoff"

// timeOffApprovedData is the payload of TimeOffApproved: the associate is away from `from` to `to` (UTC, `to` excluded) for
// the reason code, and the version of the request, which a consumer keeps the highest of per time_off_id. The associate is an
// opaque id and the reason a code of a closed list: no name, no free text, no medical detail.
type timeOffApprovedData struct {
	Site        string `json:"site"`
	TimeOffID   string `json:"time_off_id"`
	AssociateID string `json:"associate_id"`
	From        string `json:"from"`
	To          string `json:"to"`
	ReasonCode  string `json:"reason_code"`
	Version     int64  `json:"version"`
	OccurredAt  string `json:"occurred_at"`
}

// timeOffSubject is the CloudEvents subject and the Kafka key of TimeOffApproved: site/associate_id, so the decisions about
// one associate of one site stay in order. The key is a partition key and a subject, not a reference to parse: a site code or
// an associate id may hold a slash, and a consumer reads the fields from the data. An event whose parts are not valid has no
// subject, which the envelope refuses: an event of no associate fails loudly.
func timeOffSubject(v timeoff.TimeOffApproved) string {
	if !v.Site.Valid() || !v.AssociateId.Valid() {
		return ""
	}
	return v.Site.String() + "/" + v.AssociateId.String()
}

// describeTimeOff maps the events of the time off requests; any other event has no encoder.
func describeTimeOff(ev schedule.Event) (shape, error) {
	if v, ok := ev.(timeoff.TimeOffApproved); ok {
		return shape{entity: EntityTimeOff, name: v.EventName(), subject: timeOffSubject(v), at: v.OccurredAt, data: timeOffApproved(v)}, nil
	}
	return shape{}, fmt.Errorf("%w: %T", ErrNoEncoder, ev)
}

func timeOffApproved(v timeoff.TimeOffApproved) timeOffApprovedData {
	return timeOffApprovedData{
		Site: v.Site.String(), TimeOffID: v.TimeOffId.String(), AssociateID: v.AssociateId.String(), From: occurredAt(v.From), To: occurredAt(v.To),
		ReasonCode: v.Reason.String(), Version: int64(v.Version), OccurredAt: occurredAt(v.OccurredAt),
	}
}

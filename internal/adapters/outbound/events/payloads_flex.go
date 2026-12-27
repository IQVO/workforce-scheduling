package events

import (
	"fmt"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// EntityFlexOffer is the entity segment of the `type` of the flex offer events.
const EntityFlexOffer = "flexoffer"

// flexOfferData is the payload of FlexOfferOpened and FlexOfferAccepted: where the offer stands after the transition. The
// associate who took a head is not named: the events of the roster say who works the shift. A consumer keeps the highest
// `version` per `flex_offer_id` (the next offer of the same site, shift and path starts again at 1).
type flexOfferData struct {
	Site             string `json:"site"`
	FlexOfferID      string `json:"flex_offer_id"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
	Path             string `json:"path"`
	Kind             string `json:"kind"`
	HeadsOffered     int    `json:"heads_offered"`
	HeadsAccepted    int    `json:"heads_accepted"`
	Version          int64  `json:"version"`
	OccurredAt       string `json:"occurred_at"`
}

// flexOfferClosedData is the payload of FlexOfferClosed: the same fields and the reason, FILLED or a closure code.
type flexOfferClosedData struct {
	flexOfferData
	Reason string `json:"reason"`
}

// flexSubject is the CloudEvents subject and the Kafka key of the flex offer events: site/scheduled_shift_id/path, one key for
// the offers of one row of the coverage, so their transitions stay in order. The key is a partition key and a subject, not a
// reference to parse: a site code or a path may hold a slash, and a consumer reads the fields from the data. An event whose
// parts are not valid has no subject, which the envelope refuses: an event of no offer fails loudly.
func flexSubject(h flex.Header) string {
	key := flex.Key{Shift: h.ScheduledShiftId, Path: h.Path}
	if !h.Site.Valid() || !key.Shift.Valid() || !key.Path.Valid() {
		return ""
	}
	return h.Site.String() + "/" + h.ScheduledShiftId.String() + "/" + h.Path.String()
}

// describeFlex maps the events of the flex offers; any other event has no encoder.
func describeFlex(ev schedule.Event) (shape, error) {
	switch v := ev.(type) {
	case flex.FlexOfferOpened:
		return shape{entity: EntityFlexOffer, name: v.EventName(), subject: flexSubject(v.Header), at: v.OccurredAt, data: flexData(v.Header)}, nil
	case flex.FlexOfferAccepted:
		return shape{entity: EntityFlexOffer, name: v.EventName(), subject: flexSubject(v.Header), at: v.OccurredAt, data: flexData(v.Header)}, nil
	case flex.FlexOfferClosed:
		return shape{entity: EntityFlexOffer, name: v.EventName(), subject: flexSubject(v.Header), at: v.OccurredAt, data: flexOfferClosedData{flexOfferData: flexData(v.Header), Reason: v.Reason.String()}}, nil
	}
	return shape{}, fmt.Errorf("%w: %T", ErrNoEncoder, ev)
}

func flexData(h flex.Header) flexOfferData {
	return flexOfferData{
		Site: h.Site.String(), FlexOfferID: h.OfferId.String(), ScheduledShiftID: h.ScheduledShiftId.String(), Path: h.Path.String(), Kind: string(h.Kind),
		HeadsOffered: h.HeadsOffered, HeadsAccepted: h.HeadsAccepted, Version: int64(h.Version), OccurredAt: occurredAt(h.OccurredAt),
	}
}

package flex

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Event is a domain event raised by an Offer.
type Event interface {
	// EventName returns the past-tense name of the event.
	EventName() string
}

// Header is what every event of an offer says: whose offer it is and where it stands after the transition. HeadsAccepted
// is the count so far. No associate is named: the roster's own events say who works the shift, and an offer holds nothing
// about a person but an opaque id the REST read shows.
type Header struct {
	Site             shared.SiteCode
	OfferId          Id
	ScheduledShiftId shared.ScheduledShiftId
	Path             shared.QualificationName
	Kind             Kind
	HeadsOffered     int
	HeadsAccepted    int
	Version          shared.Version
	OccurredAt       time.Time
}

// FlexOfferOpened is raised when an offer is opened, at version 1.
type FlexOfferOpened struct{ Header }

// EventName returns "FlexOfferOpened".
func (FlexOfferOpened) EventName() string { return "FlexOfferOpened" }

// FlexOfferAccepted is raised for each head accepted, with the number of heads accepted so far.
type FlexOfferAccepted struct{ Header }

// EventName returns "FlexOfferAccepted".
func (FlexOfferAccepted) EventName() string { return "FlexOfferAccepted" }

// FlexOfferClosed is raised when the offer ends: FILLED when its last head was accepted, or the reason code of the closure.
// A consumer keeps the highest version per flex_offer_id (the versions of an offer count from 1 and an offer of the same site,
// shift and path that follows it starts again at 1).
type FlexOfferClosed struct {
	Header
	Reason CloseReason
}

// EventName returns "FlexOfferClosed".
func (FlexOfferClosed) EventName() string { return "FlexOfferClosed" }

func (o *Offer) header(at time.Time) Header {
	return Header{
		Site: o.site, OfferId: o.id, ScheduledShiftId: o.shift, Path: o.path, Kind: o.kind, HeadsOffered: o.heads,
		HeadsAccepted: len(o.acceptances), Version: o.version, OccurredAt: at,
	}
}

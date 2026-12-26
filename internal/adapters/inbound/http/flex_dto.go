package http

import (
	"net/url"

	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

func flexLocation(id string) string { return "/flex-offers/" + url.PathEscape(id) }

// flexOfferBody is a flex offer as the API answers it: the window as two instants in UTC (the closing excluded), the reason code,
// the heads and the state, and the stamps of the end, absent while the offer is open. No wage, cost or performance field is in it.
type flexOfferBody struct {
	ID            string `json:"id"`
	Site          string `json:"site"`
	ShiftID       string `json:"scheduled_shift_id"`
	Path          string `json:"path"`
	Kind          string `json:"kind"`
	HeadsOffered  int    `json:"heads_offered"`
	HeadsAccepted int    `json:"heads_accepted"`
	OpensAt       string `json:"opens_at"`
	ClosesAt      string `json:"closes_at"`
	ReasonCode    string `json:"reason_code"`
	State         string `json:"state"`
	CloseReason   string `json:"close_reason,omitempty"`
	Version       int64  `json:"version"`
	OpenedAt      string `json:"opened_at"`
	ClosedAt      string `json:"closed_at,omitempty"`
	UpdatedAt     string `json:"updated_at"`
	// Expired is derived at the read from the clock (OPEN and the closing instant has come); it is never stored.
	Expired bool `json:"expired"`
}

// flexAcceptanceBody is a head taken.
type flexAcceptanceBody struct {
	AssociateID string `json:"associate_id"`
	AcceptedAt  string `json:"accepted_at"`
}

// flexOfferDetailBody is an offer with its acceptances, in the order they were taken.
type flexOfferDetailBody struct {
	flexOfferBody
	Acceptances []flexAcceptanceBody `json:"acceptances"`
}

// flexAcceptedBody is the answer of an acceptance: the offer, and whether the associate held a head already.
type flexAcceptedBody struct {
	flexOfferDetailBody
	Replayed bool `json:"replayed"`
}

// flexPageBody is one page of a listing: {items, nextCursor}, the fleet's only collection shape.
type flexPageBody struct {
	Items      []flexOfferBody `json:"items"`
	NextCursor string          `json:"nextCursor,omitempty"`
}

func toFlexBody(v views.FlexOfferView) flexOfferBody {
	return flexOfferBody{
		ID: v.Id, Site: v.Site, ShiftID: v.ShiftId, Path: v.Path, Kind: v.Kind, HeadsOffered: v.HeadsOffered, HeadsAccepted: v.HeadsAccepted, OpensAt: v.OpensAt,
		ClosesAt: v.ClosesAt, ReasonCode: v.ReasonCode, State: v.State, CloseReason: v.CloseReason, Version: v.Version, OpenedAt: v.OpenedAt, ClosedAt: v.ClosedAt,
		UpdatedAt: v.UpdatedAt, Expired: v.Expired,
	}
}

func toFlexDetailBody(v views.FlexOfferDetailView) flexOfferDetailBody {
	acc := make([]flexAcceptanceBody, 0, len(v.Acceptances))
	for _, a := range v.Acceptances {
		acc = append(acc, flexAcceptanceBody{AssociateID: a.AssociateId, AcceptedAt: a.AcceptedAt})
	}
	return flexOfferDetailBody{flexOfferBody: toFlexBody(v.FlexOfferView), Acceptances: acc}
}

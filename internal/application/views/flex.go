package views

// FlexOfferView is a flex offer: the window as two instants in UTC (RFC 3339, the closing excluded), the reason code, the heads
// and the state. ClosedAt and CloseReason are empty while the offer is open. No name, wage, cost or performance field is in it.
type FlexOfferView struct {
	Id            string
	Site          string
	ShiftId       string
	Path          string
	Kind          string
	HeadsOffered  int
	HeadsAccepted int
	OpensAt       string
	ClosesAt      string
	ReasonCode    string
	State         string
	CloseReason   string
	Version       int64
	OpenedAt      string
	ClosedAt      string
	UpdatedAt     string
	// Expired is derived at the read: the offer is OPEN and its closing instant has come. It is not stored and no event says it.
	Expired bool
}

// FlexAcceptanceView is a head taken: the associate and when.
type FlexAcceptanceView struct {
	AssociateId string
	AcceptedAt  string
}

// FlexOfferDetailView is an offer with the acceptances it holds, in the order they were taken.
type FlexOfferDetailView struct {
	FlexOfferView
	Acceptances []FlexAcceptanceView
}

// FlexAcceptedView is the answer of an acceptance: the offer and whether the call was a replay of an acceptance already held.
type FlexAcceptedView struct {
	FlexOfferDetailView
	Replayed bool
}

// FlexOfferPage is one page of an offer listing; NextCursor is empty on the last page.
type FlexOfferPage struct {
	Items      []FlexOfferView
	NextCursor string
}

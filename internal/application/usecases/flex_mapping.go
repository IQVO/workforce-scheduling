package usecases

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

func toFlexView(o *flex.Offer, now time.Time) views.FlexOfferView {
	w := o.Window()
	return views.FlexOfferView{
		Id: o.Id().String(), Site: o.Site().String(), ShiftId: o.Shift().String(), Path: o.Path().String(), Kind: string(o.Kind()),
		HeadsOffered: o.HeadsOffered(), HeadsAccepted: o.HeadsAccepted(), OpensAt: instant(w.Opens), ClosesAt: instant(w.Closes),
		ReasonCode: o.Reason().String(), State: string(o.State()), CloseReason: o.CloseReason().String(), Version: int64(o.Version()),
		OpenedAt: instant(o.OpenedAt()), ClosedAt: stampInstant(o.ClosedAt()), UpdatedAt: instant(o.UpdatedAt()),
		Expired: o.ExpiredAt(now),
	}
}

func toFlexDetail(o *flex.Offer, now time.Time) views.FlexOfferDetailView {
	acc := o.Acceptances()
	out := views.FlexOfferDetailView{FlexOfferView: toFlexView(o, now), Acceptances: make([]views.FlexAcceptanceView, 0, len(acc))}
	for _, a := range acc {
		out.Acceptances = append(out.Acceptances, views.FlexAcceptanceView{AssociateId: a.Associate.String(), AcceptedAt: instant(a.At)})
	}
	return out
}

func flexSummaryView(s repository.FlexSummary, now time.Time) views.FlexOfferView {
	return views.FlexOfferView{
		Id: s.Id.String(), Site: s.Site.String(), ShiftId: s.Shift.String(), Path: s.Path.String(), Kind: string(s.Kind), HeadsOffered: s.Heads,
		HeadsAccepted: s.HeadsAccepted, OpensAt: instant(s.Opens), ClosesAt: instant(s.Closes), ReasonCode: s.Reason.String(), State: string(s.State),
		CloseReason: s.CloseReason.String(), Version: s.Version, OpenedAt: instant(s.OpenedAt), ClosedAt: stampInstant(s.ClosedAt), UpdatedAt: instant(s.UpdatedAt),
		Expired: flex.SummaryExpiredAt(s.State, s.Closes, now),
	}
}

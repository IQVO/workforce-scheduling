package usecases

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// FlexQuery pages the listing of flex offers: Site, ScheduledShiftId, Path, Kind and State narrow it (empty narrows nothing);
// Limit is 1..MaxListLimit (0 means DefaultListLimit) and Cursor is the NextCursor of the previous page.
type FlexQuery struct {
	Site             string
	ScheduledShiftId string
	Path             string
	Kind             string
	State            string
	Limit            int
	Cursor           string
}

// GetFlexOffer returns one offer with its acceptances, or ErrFlexOfferNotFound.
func (s *FlexService) GetFlexOffer(ctx context.Context, rawId string) (views.FlexOfferDetailView, error) {
	id, err := flex.NewId(rawId)
	if err != nil {
		return views.FlexOfferDetailView{}, err
	}
	o, err := s.d.Offers.Get(ctx, id)
	if err != nil {
		return views.FlexOfferDetailView{}, flexNotFound(err, id)
	}
	return toFlexDetail(o, s.d.Clock.Now()), nil
}

// ListFlexOffers serves one keyset page ordered by site, scheduled shift, path and id in byte order, strictly after the opaque
// cursor of the query. The items hold no acceptances: the offer read by id does.
func (s *FlexService) ListFlexOffers(ctx context.Context, q FlexQuery) (views.FlexOfferPage, error) {
	f, err := flexFilter(q)
	if err != nil {
		return views.FlexOfferPage{}, err
	}
	n := f.Limit
	f.Limit = n + 1
	rows, err := s.d.Offers.List(ctx, f)
	if err != nil {
		return views.FlexOfferPage{}, err
	}
	page := views.FlexOfferPage{Items: make([]views.FlexOfferView, 0, min(n, len(rows)))}
	if len(rows) > n {
		last := rows[n-1]
		page.NextCursor = encodeFlexCursor(repository.FlexCursor{Site: last.Site, Shift: last.Shift, Path: last.Path, Id: last.Id})
		rows = rows[:n]
	}
	now := s.d.Clock.Now()
	for _, r := range rows {
		page.Items = append(page.Items, flexSummaryView(r, now))
	}
	return page, nil
}

func flexFilter(q FlexQuery) (repository.FlexFilter, error) {
	var f repository.FlexFilter
	var err error
	if f.Limit, err = listLimit(q.Limit); err != nil {
		return f, err
	}
	if q.Site != "" {
		if f.Site, err = shared.NewSiteCode(q.Site); err != nil {
			return f, err
		}
	}
	if q.ScheduledShiftId != "" {
		if f.Shift, err = shared.NewScheduledShiftId(q.ScheduledShiftId); err != nil {
			return f, err
		}
	}
	if q.Path != "" {
		if f.Path, err = shared.NewQualificationName(q.Path); err != nil {
			return f, err
		}
	}
	if q.Kind != "" {
		if f.Kind, err = flex.ParseKind(q.Kind); err != nil {
			return f, fmt.Errorf("%w: kind must be VET or VTO", ErrInvalidListQuery)
		}
	}
	if st := flex.State(q.State); q.State != "" {
		if !st.Valid() {
			return f, fmt.Errorf("%w: state must be OPEN, FILLED or CLOSED", ErrInvalidListQuery)
		}
		f.State = st
	}
	f.After, err = decodeFlexCursor(q.Cursor)
	return f, err
}

type flexCursorToken struct {
	Site  string `json:"s"`
	Shift string `json:"h"`
	Path  string `json:"p"`
	Id    string `json:"i"`
}

func encodeFlexCursor(c repository.FlexCursor) string {
	raw, _ := json.Marshal(flexCursorToken{Site: c.Site.String(), Shift: c.Shift.String(), Path: c.Path.String(), Id: c.Id.String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeFlexCursor(cursor string) (*repository.FlexCursor, error) {
	if cursor == "" {
		return nil, nil
	}
	bad := fmt.Errorf("%w: cursor is not a valid page token", ErrInvalidListQuery)
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, bad
	}
	var tok flexCursorToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return nil, bad
	}
	c := repository.FlexCursor{Site: shared.SiteCode(tok.Site), Shift: shared.ScheduledShiftId(tok.Shift), Path: shared.QualificationName(tok.Path), Id: flex.Id(tok.Id)}
	if !c.Site.Valid() || !c.Shift.Valid() || !c.Path.Valid() || !c.Id.Valid() {
		return nil, bad
	}
	return &c, nil
}

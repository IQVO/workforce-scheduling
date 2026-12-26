package usecases

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// TimeOffQuery pages the listing of time off requests: Site, AssociateId and State narrow it (empty narrows nothing); From
// and To, RFC 3339 instants, keep the requests whose window overlaps the span; Limit is 1..MaxListLimit (0 means
// DefaultListLimit) and Cursor is the NextCursor of the previous page.
type TimeOffQuery struct {
	Site        string
	AssociateId string
	State       string
	From        string
	To          string
	Limit       int
	Cursor      string
}

// GetTimeOff returns one request, or ErrTimeOffNotFound.
func (s *TimeOffService) GetTimeOff(ctx context.Context, rawId string) (views.TimeOffView, error) {
	id, err := timeoff.NewId(rawId)
	if err != nil {
		return views.TimeOffView{}, err
	}
	r, err := s.d.Requests.Get(ctx, id)
	if err != nil {
		return views.TimeOffView{}, timeOffNotFound(err, id)
	}
	return toTimeOffView(r), nil
}

// ListTimeOff serves one keyset page ordered by site, associate and id in byte order, strictly after the opaque cursor of the
// query.
func (s *TimeOffService) ListTimeOff(ctx context.Context, q TimeOffQuery) (views.TimeOffPage, error) {
	f, err := timeOffFilter(q)
	if err != nil {
		return views.TimeOffPage{}, err
	}
	n := f.Limit
	f.Limit = n + 1
	rows, err := s.d.Requests.List(ctx, f)
	if err != nil {
		return views.TimeOffPage{}, err
	}
	page := views.TimeOffPage{Items: make([]views.TimeOffView, 0, min(n, len(rows)))}
	if len(rows) > n {
		last := rows[n-1]
		page.NextCursor = encodeTimeOffCursor(repository.TimeOffCursor{Site: last.Site(), Associate: last.Associate(), Id: last.Id()})
		rows = rows[:n]
	}
	for _, r := range rows {
		page.Items = append(page.Items, toTimeOffView(r))
	}
	return page, nil
}

func timeOffFilter(q TimeOffQuery) (repository.TimeOffFilter, error) {
	var f repository.TimeOffFilter
	var err error
	if f.Limit, err = listLimit(q.Limit); err != nil {
		return f, err
	}
	if q.Site != "" {
		if f.Site, err = shared.NewSiteCode(q.Site); err != nil {
			return f, err
		}
	}
	if q.AssociateId != "" {
		if f.Associate, err = shared.NewAssociateId(q.AssociateId); err != nil {
			return f, err
		}
	}
	switch st := timeoff.State(q.State); {
	case q.State == "":
	case st.Valid():
		f.State = st
	default:
		return f, fmt.Errorf("%w: state must be REQUESTED, APPROVED, DECLINED or CANCELLED", ErrInvalidListQuery)
	}
	if f.From, f.To, err = timeOffSpan(q.From, q.To); err != nil {
		return f, err
	}
	f.After, err = decodeTimeOffCursor(q.Cursor)
	return f, err
}

// timeOffSpan reads the two instants of the span; each narrows by itself, and both must leave a span that is not empty.
func timeOffSpan(from, to string) (time.Time, time.Time, error) {
	bad := fmt.Errorf("%w: from and to must be RFC 3339 instants with to after from", ErrInvalidListQuery)
	var f, t time.Time
	var err error
	if from != "" {
		if f, err = time.Parse(time.RFC3339, from); err != nil {
			return f, t, bad
		}
	}
	if to != "" {
		if t, err = time.Parse(time.RFC3339, to); err != nil {
			return f, t, bad
		}
	}
	if from != "" && to != "" && !t.After(f) {
		return f, t, bad
	}
	return f.UTC(), t.UTC(), nil
}

type timeOffCursorToken struct {
	Site      string `json:"s"`
	Associate string `json:"a"`
	Id        string `json:"i"`
}

func encodeTimeOffCursor(c repository.TimeOffCursor) string {
	raw, _ := json.Marshal(timeOffCursorToken{Site: c.Site.String(), Associate: c.Associate.String(), Id: c.Id.String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeTimeOffCursor(cursor string) (*repository.TimeOffCursor, error) {
	if cursor == "" {
		return nil, nil
	}
	bad := fmt.Errorf("%w: cursor is not a valid page token", ErrInvalidListQuery)
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, bad
	}
	var tok timeOffCursorToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return nil, bad
	}
	c := repository.TimeOffCursor{Site: shared.SiteCode(tok.Site), Associate: shared.AssociateId(tok.Associate), Id: timeoff.Id(tok.Id)}
	if !c.Site.Valid() || !c.Associate.Valid() || !c.Id.Valid() {
		return nil, bad
	}
	return &c, nil
}

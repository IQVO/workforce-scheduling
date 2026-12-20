package usecases

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const (
	// DefaultListLimit is the page size of a listing that names none.
	DefaultListLimit = 100
	// MaxListLimit is the largest page a listing serves.
	MaxListLimit = 500
)

// ErrInvalidListQuery marks a limit, status or cursor a listing refuses.
var ErrInvalidListQuery = errors.New("list limit, status or cursor is invalid")

// GetPattern returns one pattern, retired or not.
func (s *Service) GetPattern(ctx context.Context, site, code string) (views.PatternView, error) {
	st, c, err := patternKey(site, code)
	if err != nil {
		return views.PatternView{}, err
	}
	p, err := s.d.Patterns.Get(ctx, st, c)
	if err != nil {
		return views.PatternView{}, notFound(err, patternWhat(st, c))
	}
	return toPatternView(p), nil
}

// ListPatterns returns the patterns of a site ordered by shift code; retired ones only when asked.
func (s *Service) ListPatterns(ctx context.Context, site string, includeRetired bool) ([]views.PatternView, error) {
	st, err := shared.NewSiteCode(site)
	if err != nil {
		return nil, err
	}
	list, err := s.d.Patterns.ListBySite(ctx, st, includeRetired)
	if err != nil {
		return nil, err
	}
	out := make([]views.PatternView, 0, len(list))
	for _, p := range list {
		out = append(out, toPatternView(p))
	}
	return out, nil
}

// GetShift returns one scheduled shift.
func (s *Service) GetShift(ctx context.Context, id string) (views.ShiftView, error) {
	sid, err := shared.NewScheduledShiftId(id)
	if err != nil {
		return views.ShiftView{}, err
	}
	sh, err := s.d.Shifts.Get(ctx, sid)
	if err != nil {
		return views.ShiftView{}, notFound(err, "scheduled shift "+sid.String())
	}
	return toShiftView(sh), nil
}

// ListShifts serves one keyset page ordered by (date, start instant, id) ascending, strictly after
// the opaque cursor of the query.
func (s *Service) ListShifts(ctx context.Context, q ShiftQuery) (views.ShiftPage, error) {
	f, err := shiftFilter(q)
	if err != nil {
		return views.ShiftPage{}, err
	}
	n := f.Limit
	f.Limit = n + 1
	rows, err := s.d.Shifts.List(ctx, f)
	if err != nil {
		return views.ShiftPage{}, err
	}
	page := views.ShiftPage{Items: make([]views.ShiftView, 0, min(n, len(rows)))}
	for i, sh := range rows {
		if i == n {
			page.NextCursor = encodeCursor(rows[n-1])
			break
		}
		page.Items = append(page.Items, toShiftView(sh))
	}
	return page, nil
}

// shiftFilter reads and checks a query.
func shiftFilter(q ShiftQuery) (repository.ShiftFilter, error) {
	site, err := shared.NewSiteCode(q.Site)
	if err != nil {
		return repository.ShiftFilter{}, err
	}
	f := repository.ShiftFilter{Site: site}
	if f.Limit, err = listLimit(q.Limit); err != nil {
		return f, err
	}
	if f.From, f.To, err = optionalRange(q.From, q.To); err != nil {
		return f, err
	}
	if q.Code != "" {
		if f.Code, err = shared.NewShiftCode(q.Code); err != nil {
			return f, err
		}
	}
	if f.Status, err = listStatus(q.Status); err != nil {
		return f, err
	}
	f.After, err = decodeCursor(q.Cursor)
	return f, err
}

func optionalRange(from, to string) (shared.LocalDate, shared.LocalDate, error) {
	var first, last shared.LocalDate
	var err error
	if from != "" {
		if first, err = shared.ParseLocalDate(from); err != nil {
			return first, last, err
		}
	}
	if to != "" {
		if last, err = shared.ParseLocalDate(to); err != nil {
			return first, last, err
		}
	}
	if from != "" && to != "" && last.Before(first) {
		return first, last, calendar.ErrInvalidRange
	}
	return first, last, nil
}

func listStatus(v string) (calendar.ShiftStatus, error) {
	switch st := calendar.ShiftStatus(v); st {
	case "", calendar.ShiftStatusScheduled, calendar.ShiftStatusCancelled:
		return st, nil
	default:
		return "", fmt.Errorf("%w: status must be SCHEDULED or CANCELLED", ErrInvalidListQuery)
	}
}

func listLimit(limit int) (int, error) {
	if limit == 0 {
		return DefaultListLimit, nil
	}
	if limit < 1 || limit > MaxListLimit {
		return 0, fmt.Errorf("%w: limit must be 1..%d", ErrInvalidListQuery, MaxListLimit)
	}
	return limit, nil
}

type cursorToken struct {
	Date  string `json:"d"`
	Start string `json:"s"`
	Id    string `json:"i"`
}

func encodeCursor(sh *calendar.ScheduledShift) string {
	raw, _ := json.Marshal(cursorToken{Date: sh.Date().String(), Start: sh.Window().Start.UTC().Format(time.RFC3339), Id: sh.Id().String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(cursor string) (*repository.ShiftAfter, error) {
	if cursor == "" {
		return nil, nil
	}
	bad := fmt.Errorf("%w: cursor is not a valid page token", ErrInvalidListQuery)
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, bad
	}
	var tok cursorToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return nil, bad
	}
	date, derr := shared.ParseLocalDate(tok.Date)
	start, serr := time.Parse(time.RFC3339, tok.Start)
	id, ierr := shared.NewScheduledShiftId(tok.Id)
	if derr != nil || serr != nil || ierr != nil {
		return nil, bad
	}
	return &repository.ShiftAfter{Date: date, Start: start, Id: id}, nil
}

package usecases

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// KPIReports answers the reads of the KPI reports (ADR 0021). It is the one place a window, a site, a limit and a cursor are
// judged, so every list is bounded the same way: a site is named, the window is at most kpi.MaxWindowDays, a page is at
// most MaxListLimit rows. It never reads a clock but the injected one, and only to say which shifts have started.
type KPIReports struct {
	Reader ports.KPIReader
	Clock  ports.Clock
}

// KPIQuery is a report asked for: the site and the window (the dates written YYYY-MM-DD, both ends included), the page size
// (0 means DefaultListLimit) and the cursor of the previous page.
type KPIQuery struct {
	Site   string
	From   string
	To     string
	Limit  int
	Cursor string
}

// KPIPage is one page of a report: NextCursor is empty on the last.
type KPIPage[T any] struct {
	Items      []T
	NextCursor string
}

// KPIFreshness says how far the projection trails the stream: LastEventAt is the time of the newest event applied (Known is
// false while none was) and Lag is the clock minus that time, never negative.
type KPIFreshness struct {
	Known       bool
	LastEventAt time.Time
	Lag         time.Duration
}

// KPISummary is every KPI of one site over a window, as sums, and the instant the adherence counted heads that had started.
type KPISummary struct {
	Summary kpi.Summary
	AsOf    time.Time
}

// Coverage serves the coverage of the site's roster per shift date and path.
func (s *KPIReports) Coverage(ctx context.Context, q KPIQuery) (KPIPage[kpi.CoverageRow], error) {
	return listKPI(ctx, s, q, kpiCoverageKey, false, s.Reader.Coverage, func(r kpi.CoverageRow) repository.KPICursor {
		return repository.KPICursor{Date: r.Date, Key: r.Path.String()}
	})
}

// Stability serves the late changes of the site per ISO week.
func (s *KPIReports) Stability(ctx context.Context, q KPIQuery) (KPIPage[kpi.StabilityRow], error) {
	return listKPI(ctx, s, q, kpiNoKey, true, s.Reader.Stability, func(r kpi.StabilityRow) repository.KPICursor {
		return repository.KPICursor{Date: r.Week}
	})
}

// Adherence serves the aggregated misses of the site per shift date and shift.
func (s *KPIReports) Adherence(ctx context.Context, q KPIQuery) (KPIPage[kpi.AdherenceRow], error) {
	return listKPI(ctx, s, q, kpiShiftKey, false, s.Reader.Adherence, func(r kpi.AdherenceRow) repository.KPICursor {
		return repository.KPICursor{Date: r.Date, Key: r.Shift.String()}
	})
}

// Flex serves the flex offers of the site per shift date.
func (s *KPIReports) Flex(ctx context.Context, q KPIQuery) (KPIPage[kpi.FlexRow], error) {
	return listKPI(ctx, s, q, kpiNoKey, false, s.Reader.Flex, func(r kpi.FlexRow) repository.KPICursor {
		return repository.KPICursor{Date: r.Date}
	})
}

// Summary serves every KPI of the site over the window as sums. It takes no page: a limit or a cursor is refused.
func (s *KPIReports) Summary(ctx context.Context, q KPIQuery) (KPISummary, error) {
	if q.Limit != 0 || q.Cursor != "" {
		return KPISummary{}, fmt.Errorf("%w: a summary has no page", ErrInvalidListQuery)
	}
	f, err := s.filter(q)
	if err != nil {
		return KPISummary{}, err
	}
	sum, err := s.Reader.Summary(ctx, f)
	return KPISummary{Summary: sum, AsOf: f.AsOf}, err
}

// Freshness says how far the projection trails the stream.
func (s *KPIReports) Freshness(ctx context.Context) (KPIFreshness, error) {
	last, known, err := s.Reader.LastEvent(ctx)
	if err != nil || !known {
		return KPIFreshness{}, err
	}
	return KPIFreshness{Known: true, LastEventAt: last, Lag: max(0, s.Clock.Now().Sub(last))}, nil
}

// filter judges the site and the window of a query; the page is the caller's.
func (s *KPIReports) filter(q KPIQuery) (repository.KPIFilter, error) {
	site, err := shared.NewSiteCode(q.Site)
	if err != nil {
		return repository.KPIFilter{}, err
	}
	from, err := shared.ParseLocalDate(q.From)
	if err != nil {
		return repository.KPIFilter{}, err
	}
	to, err := shared.ParseLocalDate(q.To)
	if err != nil {
		return repository.KPIFilter{}, err
	}
	w, err := kpi.NewWindow(from, to)
	if err != nil {
		return repository.KPIFilter{}, windowRefused{err}
	}
	return repository.KPIFilter{Site: site, Window: w, AsOf: s.Clock.Now()}, nil
}

// windowRefused is a window the reports refuse. It is the calendar's own invalid range for whoever sorts errors (422
// invalid-range), and says its own reason, which is the reports' limit and not the calendar's.
type windowRefused struct{ cause error }

func (e windowRefused) Error() string        { return e.cause.Error() }
func (e windowRefused) Unwrap() error        { return e.cause }
func (e windowRefused) Is(target error) bool { return target == calendar.ErrInvalidRange }

// kpiKeyRule says what the second part of a cursor may hold for one report.
type kpiKeyRule func(string) bool

func kpiNoKey(k string) bool { return k == "" }
func kpiCoverageKey(k string) bool {
	_, err := shared.NewQualificationName(k)
	return err == nil && shared.QualificationName(k).Valid()
}
func kpiShiftKey(k string) bool {
	_, err := shared.NewShiftCode(k)
	return err == nil && shared.ShiftCode(k).Valid()
}

// listKPI is the paging every list shares (weeks: its rows are ISO weeks, named by their Monday, which may lie before the window): it asks the store for one row more than the page to know whether another follows
// and cuts the cursor at the last row of the page.
func listKPI[T any](ctx context.Context, s *KPIReports, q KPIQuery, keyOK kpiKeyRule, weeks bool,
	fetch func(context.Context, repository.KPIFilter) ([]T, error), position func(T) repository.KPICursor) (KPIPage[T], error) {
	f, err := s.filter(q)
	if err != nil {
		return KPIPage[T]{}, err
	}
	if f.Limit, err = listLimit(q.Limit); err != nil {
		return KPIPage[T]{}, err
	}
	if f.After, err = decodeKPICursor(q.Cursor, f.Window, keyOK, weeks); err != nil {
		return KPIPage[T]{}, err
	}
	n := f.Limit
	f.Limit = n + 1
	rows, err := fetch(ctx, f)
	if err != nil {
		return KPIPage[T]{}, err
	}
	page := KPIPage[T]{Items: make([]T, 0, min(n, len(rows)))}
	if len(rows) > n {
		page.NextCursor = encodeKPICursor(position(rows[n-1]))
		rows = rows[:n]
	}
	page.Items = append(page.Items, rows...)
	return page, nil
}

type kpiCursorToken struct {
	Date string `json:"d"`
	Key  string `json:"k"`
}

func encodeKPICursor(c repository.KPICursor) string {
	raw, _ := json.Marshal(kpiCursorToken{Date: c.Date.String(), Key: c.Key})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeKPICursor reads a page token. A token that is not one this service wrote, or that points outside the window, is an
// invalid list query: a cursor is only ever the place after a row of the same report.
func decodeKPICursor(cursor string, w kpi.Window, keyOK kpiKeyRule, weeks bool) (repository.KPICursor, error) {
	if cursor == "" {
		return repository.KPICursor{}, nil
	}
	bad := fmt.Errorf("%w: cursor is not a valid page token", ErrInvalidListQuery)
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return repository.KPICursor{}, bad
	}
	var tok kpiCursorToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return repository.KPICursor{}, bad
	}
	d, err := shared.ParseLocalDate(tok.Date)
	from := w.From
	if weeks {
		from = kpi.WeekStart(from)
	}
	if err != nil || d.Before(from) || d.After(w.To) || !keyOK(tok.Key) {
		return repository.KPICursor{}, bad
	}
	return repository.KPICursor{Date: d, Key: tok.Key}, nil
}

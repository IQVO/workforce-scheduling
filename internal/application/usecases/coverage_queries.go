package usecases

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrCoverageNotFound is the miss of a coverage row. It is also ports.ErrNotFound, so the REST edge can tell it
// from the other misses.
var ErrCoverageNotFound = errors.New("no such coverage")

type coverageMissing struct{ key coverage.Key }

func (e coverageMissing) Error() string {
	return "coverage of shift " + e.key.Shift.String() + " and path " + e.key.Path.String() + " was not found"
}

// Unwrap lets errors.Is find both sentinels.
func (e coverageMissing) Unwrap() []error { return []error{ErrCoverageNotFound, ports.ErrNotFound} }

// CoverageService answers the reads of the coverage read model.
type CoverageService struct{ reader ports.CoverageReader }

// NewCoverageService returns a CoverageService over the reader.
func NewCoverageService(reader ports.CoverageReader) *CoverageService {
	return &CoverageService{reader: reader}
}

// CoverageQuery pages the listing: Site, ScheduledShiftId, PathId and Gap ("open" or "closed") narrow it (empty
// narrows nothing), Limit is 1..MaxListLimit (0 means DefaultListLimit) and Cursor is the NextCursor of the
// previous page.
type CoverageQuery struct {
	Site             string
	ScheduledShiftId string
	PathId           string
	Gap              string
	Limit            int
	Cursor           string
}

// GetCoverage returns the row of one (scheduled shift, path), or ErrCoverageNotFound.
func (s *CoverageService) GetCoverage(ctx context.Context, shift, path string) (views.CoverageView, error) {
	key, err := coverageKey(shift, path)
	if err != nil {
		return views.CoverageView{}, err
	}
	row, err := s.reader.Get(ctx, key)
	if errors.Is(err, ports.ErrNotFound) {
		return views.CoverageView{}, coverageMissing{key: key}
	}
	if err != nil {
		return views.CoverageView{}, err
	}
	return toCoverageView(row), nil
}

func coverageKey(shift, path string) (coverage.Key, error) {
	sid, err := shared.NewScheduledShiftId(shift)
	if err != nil {
		return coverage.Key{}, err
	}
	p, err := shared.NewQualificationName(path)
	if err != nil {
		return coverage.Key{}, err
	}
	return coverage.Key{Shift: sid, Path: p}, nil
}

// ListCoverage serves one keyset page ordered by the bytes of (site, scheduled shift id, path), strictly after the
// opaque cursor of the query.
func (s *CoverageService) ListCoverage(ctx context.Context, q CoverageQuery) (views.CoveragePage, error) {
	f, err := coverageFilter(q)
	if err != nil {
		return views.CoveragePage{}, err
	}
	n := f.Limit
	f.Limit = n + 1
	rows, err := s.reader.List(ctx, f)
	if err != nil {
		return views.CoveragePage{}, err
	}
	page := views.CoveragePage{Items: make([]views.CoverageView, 0, min(n, len(rows)))}
	if len(rows) > n {
		page.NextCursor = encodeCoverageCursor(rows[n-1].Row)
		rows = rows[:n]
	}
	for _, r := range rows {
		page.Items = append(page.Items, toCoverageView(r))
	}
	return page, nil
}

func coverageFilter(q CoverageQuery) (repository.CoverageFilter, error) {
	var f repository.CoverageFilter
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
	if q.PathId != "" {
		if f.Path, err = shared.NewQualificationName(q.PathId); err != nil {
			return f, err
		}
	}
	if q.Gap != "" && q.Gap != repository.GapOpen && q.Gap != repository.GapClosed {
		return f, fmt.Errorf("%w: gap must be open or closed", ErrInvalidListQuery)
	}
	f.Gap = q.Gap
	f.After, err = decodeCoverageCursor(q.Cursor)
	return f, err
}

type coverageCursorToken struct {
	Site  string `json:"s"`
	Shift string `json:"i"`
	Path  string `json:"p"`
}

func encodeCoverageCursor(r coverage.Row) string {
	raw, _ := json.Marshal(coverageCursorToken{Site: r.Site.String(), Shift: r.Key.Shift.String(), Path: r.Key.Path.String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCoverageCursor(cursor string) (*repository.CoveragePosition, error) {
	if cursor == "" {
		return nil, nil
	}
	bad := fmt.Errorf("%w: cursor is not a valid page token", ErrInvalidListQuery)
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, bad
	}
	var tok coverageCursorToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return nil, bad
	}
	site := shared.SiteCode(tok.Site)
	key := coverage.Key{Shift: shared.ScheduledShiftId(tok.Shift), Path: shared.QualificationName(tok.Path)}
	if !site.Valid() || !key.Valid() {
		return nil, bad
	}
	return &repository.CoveragePosition{Site: site, Key: key}, nil
}

func toCoverageView(e repository.CoverageEntry) views.CoverageView {
	r := e.Row
	return views.CoverageView{ShiftCancelled: e.ShiftCancelled,
		Site: r.Site.String(), ScheduledShiftId: r.Key.Shift.String(), PathId: r.Key.Path.String(),
		RequiredHeads: r.Required, RequiredVersion: r.RequiredVersion, PublishedHeads: r.Published, DraftHeads: r.Draft,
		GapHeads: r.Gap, SiteMismatch: r.SiteMismatch, Version: r.Version, UpdatedAt: r.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// ListUnmatched serves one keyset page of the stored plans that name no scheduled shift, with the count of all of
// them, in the byte order of (site, shift id, path).
func (s *CoverageService) ListUnmatched(ctx context.Context, limit int, cursor string) (views.UnmatchedPage, error) {
	n, err := listLimit(limit)
	if err != nil {
		return views.UnmatchedPage{}, err
	}
	after, err := decodeUnmatchedCursor(cursor)
	if err != nil {
		return views.UnmatchedPage{}, err
	}
	total, err := s.reader.CountUnmatched(ctx)
	if err != nil {
		return views.UnmatchedPage{}, err
	}
	rows, err := s.reader.Unmatched(ctx, repository.UnmatchedFilter{After: after, Limit: n + 1})
	if err != nil {
		return views.UnmatchedPage{}, err
	}
	page := views.UnmatchedPage{Count: total, Items: make([]views.UnmatchedPlanView, 0, min(n, len(rows)))}
	if len(rows) > n {
		page.NextCursor = encodeUnmatchedCursor(rows[n-1].Key)
		rows = rows[:n]
	}
	for _, r := range rows {
		page.Items = append(page.Items, toUnmatchedView(r))
	}
	return page, nil
}

type unmatchedCursorToken struct {
	Site  string `json:"s"`
	Shift string `json:"i"`
	Path  string `json:"p"`
}

func encodeUnmatchedCursor(k coverage.PlanKey) string {
	raw, _ := json.Marshal(unmatchedCursorToken{Site: k.Site.String(), Shift: k.ShiftId, Path: k.Path.String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeUnmatchedCursor(cursor string) (*coverage.PlanKey, error) {
	if cursor == "" {
		return nil, nil
	}
	bad := fmt.Errorf("%w: cursor is not a valid page token", ErrInvalidListQuery)
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, bad
	}
	var tok unmatchedCursorToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return nil, bad
	}
	key := coverage.PlanKey{Site: shared.SiteCode(tok.Site), ShiftId: tok.Shift, Path: shared.QualificationName(tok.Path)}
	probe := coverage.Requirement{Key: key, Hours: 1, HeadsSource: coverage.SourceRequest, Version: 1}
	if probe.Validate() != nil {
		return nil, bad
	}
	return &key, nil
}

func toUnmatchedView(r coverage.Requirement) views.UnmatchedPlanView {
	v := views.UnmatchedPlanView{
		Site: r.Key.Site.String(), ShiftId: r.Key.ShiftId, PathId: r.Key.Path.String(), PlannedHeads: r.PlannedHeads,
		Hours: r.Hours, HeadsSource: string(r.HeadsSource), Version: r.Version,
	}
	if !r.ShiftStart.IsZero() {
		v.ShiftStart = r.ShiftStart.UTC().Format(time.RFC3339)
	}
	return v
}

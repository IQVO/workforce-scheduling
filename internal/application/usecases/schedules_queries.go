package usecases

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ScheduleQuery pages the listing of schedules: Site and Status narrow it (empty narrows nothing), Limit is
// 1..MaxListLimit (0 means DefaultListLimit) and Cursor is the NextCursor of the previous page.
type ScheduleQuery struct {
	Site   string
	Status string
	Limit  int
	Cursor string
}

// ListSchedules serves one keyset page ordered by site (byte order) and first day, strictly after the opaque
// cursor of the query.
func (s *ScheduleService) ListSchedules(ctx context.Context, q ScheduleQuery) (views.SchedulePage, error) {
	f, err := scheduleFilter(q)
	if err != nil {
		return views.SchedulePage{}, err
	}
	n := f.Limit
	f.Limit = n + 1
	rows, err := s.d.Schedules.List(ctx, f)
	if err != nil {
		return views.SchedulePage{}, err
	}
	page := views.SchedulePage{Items: make([]views.ScheduleView, 0, min(n, len(rows)))}
	if len(rows) > n {
		page.NextCursor = encodeScheduleCursor(rows[n-1].Key)
		rows = rows[:n]
	}
	keys := make([]schedule.ScheduleKey, 0, len(rows))
	for _, r := range rows {
		keys = append(keys, r.Key)
	}
	cancelled, err := s.d.Roster.CancelledAssignments(ctx, keys)
	if err != nil {
		return views.SchedulePage{}, err
	}
	for _, r := range rows {
		page.Items = append(page.Items, summaryView(r, cancelled[r.Key]))
	}
	return page, nil
}

func scheduleFilter(q ScheduleQuery) (repository.ScheduleFilter, error) {
	var f repository.ScheduleFilter
	var err error
	if f.Limit, err = listLimit(q.Limit); err != nil {
		return f, err
	}
	if q.Site != "" {
		if f.Site, err = shared.NewSiteCode(q.Site); err != nil {
			return f, err
		}
	}
	switch st := schedule.Status(q.Status); st {
	case "", schedule.StatusDraft, schedule.StatusPublished:
		f.Status = st
	default:
		return f, fmt.Errorf("%w: status must be DRAFT or PUBLISHED", ErrInvalidListQuery)
	}
	f.After, err = decodeScheduleCursor(q.Cursor)
	return f, err
}

type scheduleCursorToken struct {
	Site string `json:"s"`
	From string `json:"f"`
	To   string `json:"t"`
}

func encodeScheduleCursor(k schedule.ScheduleKey) string {
	raw, _ := json.Marshal(scheduleCursorToken{Site: k.Site.String(), From: k.From.String(), To: k.To.String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeScheduleCursor(cursor string) (*schedule.ScheduleKey, error) {
	if cursor == "" {
		return nil, nil
	}
	bad := fmt.Errorf("%w: cursor is not a valid page token", ErrInvalidListQuery)
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, bad
	}
	var tok scheduleCursorToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return nil, bad
	}
	key, err := ScheduleRef(tok).key()
	if err != nil || key.Site.String() != tok.Site {
		return nil, bad
	}
	return &key, nil
}

func summaryView(r repository.ScheduleSummary, cancelled int) views.ScheduleView {
	v := views.ScheduleView{
		Site: r.Key.Site.String(), From: r.Key.From.String(), To: r.Key.To.String(), Status: string(r.Status), Version: r.Version,
		AssignmentCount: r.AssignmentCount, LateChanges: r.LateChanges, CancelledAssignments: cancelled,
		OpenedAt: r.OpenedAt.UTC().Format(time.RFC3339), UpdatedAt: r.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if !r.PublishedAt.IsZero() {
		v.PublishedAt = r.PublishedAt.UTC().Format(time.RFC3339)
	}
	return v
}

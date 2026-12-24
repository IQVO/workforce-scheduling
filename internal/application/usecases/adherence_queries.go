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
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrAdherenceNotFound is the miss of an adherence row. It is also ports.ErrNotFound, so the REST edge can tell it
// from the other misses.
var ErrAdherenceNotFound = errors.New("no such adherence")

type adherenceMissing struct{ key adherence.Key }

func (e adherenceMissing) Error() string {
	return "adherence of shift " + e.key.Shift.String() + " and associate " + e.key.Associate.String() + " was not found"
}

// Unwrap lets errors.Is find both sentinels.
func (e adherenceMissing) Unwrap() []error { return []error{ErrAdherenceNotFound, ports.ErrNotFound} }

// AdherenceService answers the reads of the adherence read model.
type AdherenceService struct{ reader ports.AdherenceReader }

// NewAdherenceService returns an AdherenceService over the reader.
func NewAdherenceService(reader ports.AdherenceReader) *AdherenceService {
	return &AdherenceService{reader: reader}
}

// AdherenceQuery pages the listing: Site, AssociateId, ScheduledShiftId and Status narrow it (empty narrows nothing),
// From and To are shift dates YYYY-MM-DD in the zone of the site, both inclusive, Limit is 1..MaxListLimit (0 means
// DefaultListLimit) and Cursor is the NextCursor of the previous page.
type AdherenceQuery struct {
	Site             string
	AssociateId      string
	ScheduledShiftId string
	Status           string
	From             string
	To               string
	Limit            int
	Cursor           string
}

// GetAdherence returns the adherence of the associate on the shift, or ErrAdherenceNotFound.
func (s *AdherenceService) GetAdherence(ctx context.Context, shift, associate string) (views.AdherenceView, error) {
	sid, err := shared.NewScheduledShiftId(shift)
	if err != nil {
		return views.AdherenceView{}, err
	}
	who, err := shared.NewAssociateId(associate)
	if err != nil {
		return views.AdherenceView{}, err
	}
	key := adherence.Key{Shift: sid, Associate: who}
	row, err := s.reader.Get(ctx, key)
	if errors.Is(err, ports.ErrNotFound) {
		return views.AdherenceView{}, adherenceMissing{key: key}
	}
	if err != nil {
		return views.AdherenceView{}, err
	}
	return toAdherenceView(row), nil
}

// ListAdherence serves one keyset page ordered by the bytes of (site, scheduled shift id, associate), strictly after
// the opaque cursor of the query.
func (s *AdherenceService) ListAdherence(ctx context.Context, q AdherenceQuery) (views.AdherencePage, error) {
	f, err := adherenceFilter(q)
	if err != nil {
		return views.AdherencePage{}, err
	}
	n := f.Limit
	f.Limit = n + 1
	rows, err := s.reader.List(ctx, f)
	if err != nil {
		return views.AdherencePage{}, err
	}
	page := views.AdherencePage{Items: make([]views.AdherenceView, 0, min(n, len(rows)))}
	if len(rows) > n {
		page.NextCursor = encodeAdherenceCursor(rows[n-1].Row)
		rows = rows[:n]
	}
	for _, r := range rows {
		page.Items = append(page.Items, toAdherenceView(r))
	}
	return page, nil
}

func adherenceFilter(q AdherenceQuery) (repository.AdherenceFilter, error) {
	var f repository.AdherenceFilter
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
	if q.ScheduledShiftId != "" {
		if f.Shift, err = shared.NewScheduledShiftId(q.ScheduledShiftId); err != nil {
			return f, err
		}
	}
	if q.Status != "" {
		if f.Status = adherence.Status(q.Status); !f.Status.Valid() {
			return f, fmt.Errorf("%w: status must be one of pending, on_time, late, no_show, early_leave, cancelled", ErrInvalidListQuery)
		}
	}
	if err = adherenceDays(&f, q); err != nil {
		return f, err
	}
	f.After, err = decodeAdherenceCursor(q.Cursor)
	return f, err
}

// adherenceDays reads the two dates of the query; an inverted range is refused.
func adherenceDays(f *repository.AdherenceFilter, q AdherenceQuery) (err error) {
	if q.From != "" {
		if f.From, err = shared.ParseLocalDate(q.From); err != nil {
			return err
		}
	}
	if q.To != "" {
		if f.To, err = shared.ParseLocalDate(q.To); err != nil {
			return err
		}
	}
	if q.From != "" && q.To != "" && f.To.Before(f.From) {
		return fmt.Errorf("%w: to is before from", ErrInvalidListQuery)
	}
	return nil
}

type adherenceCursorToken struct {
	Site      string `json:"s"`
	Shift     string `json:"i"`
	Associate string `json:"a"`
}

func encodeAdherenceCursor(r adherence.Row) string {
	raw, _ := json.Marshal(adherenceCursorToken{Site: r.Site.String(), Shift: r.Shift.String(), Associate: r.Associate.String()})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeAdherenceCursor(cursor string) (*repository.AdherencePosition, error) {
	if cursor == "" {
		return nil, nil
	}
	bad := fmt.Errorf("%w: cursor is not a valid page token", ErrInvalidListQuery)
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, bad
	}
	var tok adherenceCursorToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return nil, bad
	}
	site := shared.SiteCode(tok.Site)
	key := adherence.Key{Shift: shared.ScheduledShiftId(tok.Shift), Associate: shared.AssociateId(tok.Associate)}
	if !site.Valid() || !key.Valid() {
		return nil, bad
	}
	return &repository.AdherencePosition{Site: site, Key: key}, nil
}

func instant(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func optionalInstant(t *time.Time) string {
	if t == nil {
		return ""
	}
	return instant(*t)
}

func toAdherenceView(e repository.AdherenceEntry) views.AdherenceView {
	r := e.Row
	return views.AdherenceView{
		Site: r.Site.String(), ScheduledShiftId: r.Shift.String(), AssociateId: r.Associate.String(), ScheduleFrom: r.From.String(), ScheduleTo: r.To.String(),
		ShiftDate: r.Day.String(), ScheduledStart: instant(r.Start), ScheduledEnd: instant(r.End), Status: string(r.Status), StartedAt: optionalInstant(r.StartedAt),
		EndedAt: optionalInstant(r.EndedAt), MinutesLate: r.MinutesLate, MinutesEarly: r.MinutesEarly, ShiftCancelled: e.ShiftCancelled, Version: r.Version,
		EvaluatedAt: instant(r.EvaluatedAt),
	}
}

// ListUnmatched serves one keyset page of the stored attendance facts that name no site, with the count of all of
// them, in the byte order of their CloudEvents id.
func (s *AdherenceService) ListUnmatched(ctx context.Context, limit int, cursor string) (views.UnmatchedAttendancePage, error) {
	n, err := listLimit(limit)
	if err != nil {
		return views.UnmatchedAttendancePage{}, err
	}
	after, err := decodeAttendanceCursor(cursor)
	if err != nil {
		return views.UnmatchedAttendancePage{}, err
	}
	total, err := s.reader.CountUnmatched(ctx)
	if err != nil {
		return views.UnmatchedAttendancePage{}, err
	}
	rows, err := s.reader.Unmatched(ctx, repository.UnmatchedAttendanceFilter{After: after, Limit: n + 1})
	if err != nil {
		return views.UnmatchedAttendancePage{}, err
	}
	page := views.UnmatchedAttendancePage{Count: total, Items: make([]views.UnmatchedAttendanceView, 0, min(n, len(rows)))}
	if len(rows) > n {
		page.NextCursor = encodeAttendanceCursor(rows[n-1].ID)
		rows = rows[:n]
	}
	for _, r := range rows {
		page.Items = append(page.Items, views.UnmatchedAttendanceView{
			EventId: r.ID, AssociateId: r.Associate.String(), Kind: string(r.Kind), OccurredAt: instant(r.At), ReceivedAt: instant(r.ReceivedAt),
		})
	}
	return page, nil
}

func encodeAttendanceCursor(id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(id))
}

func decodeAttendanceCursor(cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(raw) == 0 || len(raw) > 256 {
		return "", fmt.Errorf("%w: cursor is not a valid page token", ErrInvalidListQuery)
	}
	return string(raw), nil
}

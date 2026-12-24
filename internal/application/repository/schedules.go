package repository

import (
	"errors"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrInvalidScheduleFilter is returned by a schedule repository for a filter it cannot serve: a non-positive
// limit or a status that is not one.
var ErrInvalidScheduleFilter = errors.New("repository: invalid schedule filter")

// ScheduleFilter narrows a listing of schedules. A zero field narrows nothing, except Limit, which must be
// positive. The listing is ordered by site (byte order) and first day and starts strictly after After.
type ScheduleFilter struct {
	Site   shared.SiteCode
	Status schedule.Status
	After  *schedule.ScheduleKey
	Limit  int
}

// ScheduleSummary is a schedule without its assignments, as a listing serves it.
type ScheduleSummary struct {
	Key             schedule.ScheduleKey
	Status          schedule.Status
	Version         int64
	LateChanges     int
	AssignmentCount int
	OpenedAt        time.Time
	UpdatedAt       time.Time
	PublishedAt     time.Time
}

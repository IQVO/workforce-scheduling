package events

import (
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// EntityCoverage is the entity segment of the `type` of the coverage events.
const EntityCoverage = "coverage"

// coverageGapDetectedData is the payload of CoverageGapDetected: the heads a plan requires of a path on a scheduled
// shift against the heads of the published roster, the gap between them and the version of the coverage row, which a
// consumer keeps the highest of per (scheduled_shift_id, path_id). The gap is 0 when the roster closed it.
type coverageGapDetectedData struct {
	Site             string `json:"site"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
	PathID           string `json:"path_id"`
	RequiredHeads    int    `json:"required_heads"`
	PublishedHeads   int    `json:"published_heads"`
	GapHeads         int    `json:"gap_heads"`
	RequiredVersion  int64  `json:"required_version"`
	Version          int64  `json:"version"`
	OccurredAt       string `json:"occurred_at"`
}

// coverageEvaluatedData is the payload of CoverageEvaluated: the heads a plan requires of a path on a scheduled shift, the heads
// scheduled on it (the published rosters whose assignment names the path), the heads that count (the scheduled heads, never above
// the required) and the version of the coverage row, which a consumer keeps the highest of per (scheduled_shift_id, path_id).
type coverageEvaluatedData struct {
	Site             string `json:"site"`
	ScheduledShiftID string `json:"scheduled_shift_id"`
	PathID           string `json:"path_id"`
	RequiredHeads    int    `json:"required_heads"`
	ScheduledHeads   int    `json:"scheduled_heads"`
	CountedHeads     int    `json:"counted_heads"`
	Version          int64  `json:"version"`
	OccurredAt       string `json:"occurred_at"`
}

// coverageSubject is the CloudEvents subject and the Kafka key of CoverageGapDetected: site/scheduled_shift_id/path_id,
// one key per row of the coverage, so the changes of one row stay in order. An event whose parts are not valid has no
// subject, which the envelope refuses: an event of no row fails loudly.
func coverageSubject(site shared.SiteCode, shift shared.ScheduledShiftId, path shared.QualificationName) string {
	key := coverage.Key{Shift: shift, Path: path}
	if !site.Valid() || !key.Valid() {
		return ""
	}
	return site.String() + "/" + shift.String() + "/" + path.String()
}

// describeCoverage maps the events of the coverage; any other event has no encoder.
func describeCoverage(ev schedule.Event) (shape, error) {
	if v, ok := ev.(coverage.CoverageGapDetected); ok {
		return shape{entity: EntityCoverage, name: v.EventName(), subject: coverageSubject(v.Site, v.ScheduledShiftId, v.Path), at: v.OccurredAt, data: gapDetectedData(v)}, nil
	}
	if v, ok := ev.(coverage.CoverageEvaluated); ok {
		return shape{entity: EntityCoverage, name: v.EventName(), subject: coverageSubject(v.Site, v.ScheduledShiftId, v.Path), at: v.OccurredAt, data: evaluatedData(v)}, nil
	}
	return describeAdherence(ev)
}

func gapDetectedData(v coverage.CoverageGapDetected) coverageGapDetectedData {
	return coverageGapDetectedData{
		Site: v.Site.String(), ScheduledShiftID: v.ScheduledShiftId.String(), PathID: v.Path.String(), RequiredHeads: v.Required,
		PublishedHeads: v.Published, GapHeads: v.Gap, RequiredVersion: v.RequiredVersion, Version: int64(v.Version), OccurredAt: occurredAt(v.OccurredAt),
	}
}

func evaluatedData(v coverage.CoverageEvaluated) coverageEvaluatedData {
	return coverageEvaluatedData{
		Site: v.Site.String(), ScheduledShiftID: v.ScheduledShiftId.String(), PathID: v.Path.String(), RequiredHeads: v.Required,
		ScheduledHeads: v.Scheduled, CountedHeads: v.Counted, Version: int64(v.Version), OccurredAt: occurredAt(v.OccurredAt),
	}
}

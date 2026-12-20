package calendar

import (
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// PatternSnapshot is the persisted form of a ShiftPattern.
type PatternSnapshot struct {
	Site            string
	Code            string
	Name            string
	Zone            string
	Weekdays        []time.Weekday
	Start           string
	End             string
	CrossesMidnight bool
	Breaks          []PlannedBreak
	Status          string
	Version         int64
}

// Snapshot returns the persisted form of the pattern.
func (p ShiftPattern) Snapshot() PatternSnapshot {
	return PatternSnapshot{
		Site:            p.site.String(),
		Code:            p.code.String(),
		Name:            p.def.Name,
		Zone:            p.def.Zone,
		Weekdays:        slices.Clone(p.def.Weekdays),
		Start:           p.def.Start.String(),
		End:             p.def.End.String(),
		CrossesMidnight: p.def.CrossesMidnight,
		Breaks:          copyBreaks(p.def.Breaks),
		Status:          string(p.status),
		Version:         int64(p.version),
	}
}

// RestorePattern rebuilds a pattern from its snapshot and re-checks every invariant. Any
// broken invariant, including a site or name that is not trimmed or weekdays that are not sorted
// and unique, is ErrInvalidSnapshot (and the cause).
func RestorePattern(s PatternSnapshot) (*ShiftPattern, error) {
	site, err := shared.NewSiteCode(s.Site)
	if err != nil {
		return nil, snapshotError(err)
	}
	code, err := shared.NewShiftCode(s.Code)
	if err != nil {
		return nil, snapshotError(err)
	}
	def, err := snapshotDefinition(s)
	if err != nil {
		return nil, snapshotError(err)
	}
	norm, loc, err := normalizeDefinition(def)
	if err != nil {
		return nil, snapshotError(err)
	}
	if site.String() != s.Site || norm.Name != s.Name || !slices.Equal(norm.Weekdays, s.Weekdays) {
		return nil, ErrInvalidSnapshot
	}
	status := PatternStatus(s.Status)
	if (status != PatternActive && status != PatternRetired) || s.Version < 1 {
		return nil, ErrInvalidSnapshot
	}
	return &ShiftPattern{site: site, code: code, def: norm, loc: loc, status: status, version: shared.Version(s.Version)}, nil
}

func snapshotDefinition(s PatternSnapshot) (PatternDefinition, error) {
	start, err := shared.ParseTimeOfDay(s.Start)
	if err != nil {
		return PatternDefinition{}, err
	}
	end, err := shared.ParseTimeOfDay(s.End)
	if err != nil {
		return PatternDefinition{}, err
	}
	return PatternDefinition{
		Name: s.Name, Zone: s.Zone, Weekdays: s.Weekdays, Start: start, End: end,
		CrossesMidnight: s.CrossesMidnight, Breaks: s.Breaks,
	}, nil
}

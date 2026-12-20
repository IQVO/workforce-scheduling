package calendar

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// PatternStatus is the lifecycle state of a ShiftPattern.
type PatternStatus string

const (
	// PatternActive is a pattern that produces shifts.
	PatternActive PatternStatus = "ACTIVE"
	// PatternRetired is a pattern that stays readable and produces no new shifts.
	PatternRetired PatternStatus = "RETIRED"
)

// PatternDefinition holds the definable fields of a ShiftPattern. Site and code are the
// identity of the pattern and are not part of it.
type PatternDefinition struct {
	Name            string
	Zone            string
	Weekdays        []time.Weekday
	Start           shared.TimeOfDay
	End             shared.TimeOfDay
	CrossesMidnight bool
	Breaks          []PlannedBreak
}

// ShiftPattern says on which weekdays a shift runs and at which local clock times. Its
// identity is the site and the shift code: the pattern id is the shift code.
type ShiftPattern struct {
	site    shared.SiteCode
	code    shared.ShiftCode
	def     PatternDefinition
	loc     *time.Location
	status  PatternStatus
	version shared.Version
}

// NewShiftPattern defines a pattern at version 1, active.
func NewShiftPattern(site shared.SiteCode, code shared.ShiftCode, def PatternDefinition) (*ShiftPattern, error) {
	if !site.Valid() {
		return nil, shared.ErrInvalidSiteCode
	}
	if !code.Valid() {
		return nil, shared.ErrInvalidShiftCode
	}
	norm, loc, err := normalizeDefinition(def)
	if err != nil {
		return nil, err
	}
	return &ShiftPattern{site: site, code: code, def: norm, loc: loc, status: PatternActive, version: 1}, nil
}

// Redefine replaces every definable field; the site and the code never change. A retired
// pattern is refused.
func (p *ShiftPattern) Redefine(def PatternDefinition) error {
	if p.status == PatternRetired {
		return ErrPatternRetired
	}
	norm, loc, err := normalizeDefinition(def)
	if err != nil {
		return err
	}
	p.def, p.loc = norm, loc
	p.version = p.version.Next()
	return nil
}

// Retire stops the pattern producing new shifts; it stays readable.
func (p *ShiftPattern) Retire() error {
	if p.status == PatternRetired {
		return ErrPatternRetired
	}
	p.status = PatternRetired
	p.version = p.version.Next()
	return nil
}

// Site returns the site of the pattern.
func (p ShiftPattern) Site() shared.SiteCode { return p.site }

// Code returns the shift code, which is the pattern id.
func (p ShiftPattern) Code() shared.ShiftCode { return p.code }

// Name returns the trimmed name.
func (p ShiftPattern) Name() string { return p.def.Name }

// Zone returns the IANA zone name.
func (p ShiftPattern) Zone() string { return p.def.Zone }

// Weekdays returns the sorted, de-duplicated weekdays the pattern runs on.
func (p ShiftPattern) Weekdays() []time.Weekday { return slices.Clone(p.def.Weekdays) }

// Start returns the local start time.
func (p ShiftPattern) Start() shared.TimeOfDay { return p.def.Start }

// End returns the local end time.
func (p ShiftPattern) End() shared.TimeOfDay { return p.def.End }

// CrossesMidnight reports whether the shift ends on the day after it starts.
func (p ShiftPattern) CrossesMidnight() bool { return p.def.CrossesMidnight }

// Breaks returns a copy of the planned breaks.
func (p ShiftPattern) Breaks() []PlannedBreak { return copyBreaks(p.def.Breaks) }

// Status returns the lifecycle state.
func (p ShiftPattern) Status() PatternStatus { return p.status }

// Version returns the version of the pattern.
func (p ShiftPattern) Version() shared.Version { return p.version }

// nominalMinutes returns the length of a window written as clock times. The overnight flag
// adds a day, so a flag that disagrees with the clock times (an end before the start without
// it, an end after the start with it) and a start equal to the end all give a length outside
// 30 minutes..16 hours and are refused with the same range check.
func nominalMinutes(start, end shared.TimeOfDay, crosses bool) (int, error) {
	length := end.Minutes() - start.Minutes()
	if crosses {
		length += 24 * 60
	}
	if !lengthInRange(length) {
		return 0, ErrInvalidWindow
	}
	return length, nil
}

// normalizeDefinition validates a definition and returns its canonical form and zone.
func normalizeDefinition(def PatternDefinition) (PatternDefinition, *time.Location, error) {
	name := strings.TrimSpace(def.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > MaxNameLength || strings.ContainsFunc(name, unicode.IsControl) {
		return PatternDefinition{}, nil, ErrInvalidName
	}
	loc, err := loadZone(def.Zone)
	if err != nil {
		return PatternDefinition{}, nil, err
	}
	days, err := canonicalWeekdays(def.Weekdays)
	if err != nil {
		return PatternDefinition{}, nil, err
	}
	if !def.Start.Valid() || !def.End.Valid() {
		return PatternDefinition{}, nil, ErrInvalidWindow
	}
	length, err := nominalMinutes(def.Start, def.End, def.CrossesMidnight)
	if err != nil {
		return PatternDefinition{}, nil, err
	}
	if err := ValidateBreaks(def.Breaks, length); err != nil {
		return PatternDefinition{}, nil, err
	}
	norm := def
	norm.Name, norm.Weekdays, norm.Breaks = name, days, copyBreaks(def.Breaks)
	return norm, loc, nil
}

// zoneName is the shape of a canonical IANA zone name: one or more path segments, each starting
// with an upper-case letter. It keeps out names that only some file systems resolve (a name in
// the wrong case, a doubled slash) and the tzdata directories that are not zones (posix/..., posixrules).
var zoneName = regexp.MustCompile(`^[A-Z][A-Za-z0-9_+-]*(/[A-Z][A-Za-z0-9_+-]*)*$`)

// shoutedWord matches four upper-case letters in a row, as in "EUROPE/LISBON": no IANA segment has
// one, and a case-insensitive file system would load the name that has.
var shoutedWord = regexp.MustCompile(`[A-Z]{4}`)

// loadZone loads a zone by its canonical IANA name. "UTC" is the only name accepted without a
// slash: the others (EST, GMT, Factory, and "Local") are legacy links or not zones.
func loadZone(name string) (*time.Location, error) {
	if !zoneName.MatchString(name) || shoutedWord.MatchString(name) || (name != "UTC" && !strings.Contains(name, "/")) {
		return nil, ErrInvalidZone
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, ErrInvalidZone
	}
	return loc, nil
}

func canonicalWeekdays(in []time.Weekday) ([]time.Weekday, error) {
	if len(in) == 0 {
		return nil, ErrInvalidWeekdays
	}
	days := slices.Clone(in)
	slices.Sort(days)
	days = slices.Compact(days)
	if days[0] < time.Sunday || days[len(days)-1] > time.Saturday {
		return nil, ErrInvalidWeekdays
	}
	return days, nil
}

func snapshotError(cause error) error { return fmt.Errorf("%w: %w", ErrInvalidSnapshot, cause) }

package kpi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrInvalidFact marks a fact that breaks the contract of the event it came from: no retry can fix it, so a consumer sends
// the message to its dead-letter topic.
var ErrInvalidFact = errors.New("kpi: the fact breaks the contract of its event")

// Newer reports whether an incoming version replaces the held one: only a strictly higher version does, so a redelivery
// and an older event that arrives late change nothing.
func Newer(held, incoming int64) bool { return incoming > held }

// AssociateRef is the reference a projection keeps instead of an associate id: the first 16 bytes of a SHA-256 over the id
// under a fixed label, as 32 hex digits. It is stable (the same associate is the same row) and it is not a way to read
// the id back; it is not a secret either, only a way not to store the id where a report could expose it.
func AssociateRef(id shared.AssociateId) string {
	sum := sha256.Sum256([]byte("workforce-scheduling/kpi/associate/v1\x00" + id.String()))
	return hex.EncodeToString(sum[:16])
}

// Fact is one fact a KPI is folded from. The set is closed: the types of this file are the only ones.
type Fact interface {
	// Validate says whether the fact is what its event's contract allows (ErrInvalidFact otherwise).
	Validate() error
	isFact()
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidFact, fmt.Sprintf(format, args...))
}

func checkKey(site shared.SiteCode, shift shared.ScheduledShiftId, version int64) error {
	if !site.Valid() {
		return invalid("site is not a site code")
	}
	if !shift.Valid() {
		return invalid("scheduled_shift_id is not a scheduled shift id")
	}
	if version < 1 {
		return invalid("version must be at least 1")
	}
	return nil
}

// ShiftFact is what ShiftScheduled and ShiftCancelled say of a scheduled shift: where it is in the calendar and whether it
// still stands. The calendar day is the dimension every report is cut by.
type ShiftFact struct {
	Shift     shared.ScheduledShiftId
	Site      shared.SiteCode
	Date      shared.LocalDate
	Code      shared.ShiftCode
	Cancelled bool
	Version   int64
}

func (ShiftFact) isFact() {}

// Validate implements Fact.
func (f ShiftFact) Validate() error {
	if err := checkKey(f.Site, f.Shift, f.Version); err != nil {
		return err
	}
	if !f.Date.Valid() {
		return invalid("shift_date is not a calendar day")
	}
	if !f.Code.Valid() {
		return invalid("shift_code is not a shift code")
	}
	return nil
}

// CoverageFact is what CoverageEvaluated says of one (scheduled shift, path): the heads a plan requires and the heads
// scheduled by the published rosters (Published).
type CoverageFact struct {
	Site      shared.SiteCode
	Shift     shared.ScheduledShiftId
	Path      shared.QualificationName
	Required  int
	Published int
	Version   int64
}

func (CoverageFact) isFact() {}

// Validate implements Fact.
func (f CoverageFact) Validate() error {
	if err := checkKey(f.Site, f.Shift, f.Version); err != nil {
		return err
	}
	if !f.Path.Valid() {
		return invalid("path_id is not a path")
	}
	if f.Required < 0 || f.Published < 0 {
		return invalid("heads must not be negative")
	}
	return nil
}

// GapFact is what CoverageGapDetected says of one (scheduled shift, path): whether a gap is open and how wide. It is kept
// apart from the coverage itself, which CoverageEvaluated says whole: this is the count of gap announcements, the alert.
type GapFact struct {
	Site    shared.SiteCode
	Shift   shared.ScheduledShiftId
	Path    shared.QualificationName
	Gap     int
	Version int64
}

func (GapFact) isFact() {}

// Validate implements Fact.
func (f GapFact) Validate() error {
	if err := checkKey(f.Site, f.Shift, f.Version); err != nil {
		return err
	}
	if !f.Path.Valid() {
		return invalid("path_id is not a path")
	}
	if f.Gap < 0 {
		return invalid("gap_heads must not be negative")
	}
	return nil
}

// LateKind says which way a late change went.
type LateKind string

// The two late changes: an assignment added, or removed, inside the notice window of the site's work rules.
const (
	LateAdded   LateKind = "added"
	LateRemoved LateKind = "removed"
)

// AssignmentFact is what AssociateScheduled (Present) and AssociateUnscheduled (not Present) say of one assignment of a
// published roster. Late is the producer's flag: the change was made inside the notice window.
type AssignmentFact struct {
	Site      shared.SiteCode
	Shift     shared.ScheduledShiftId
	Associate shared.AssociateId
	Present   bool
	Late      bool
	Start     time.Time
	End       time.Time
	Version   int64
}

func (AssignmentFact) isFact() {}

// Validate implements Fact.
func (f AssignmentFact) Validate() error {
	if err := checkKey(f.Site, f.Shift, f.Version); err != nil {
		return err
	}
	if !f.Associate.Valid() {
		return invalid("associate_id is not an associate id")
	}
	if f.Start.IsZero() {
		return invalid("shift_start is missing")
	}
	if !f.End.After(f.Start) || f.Minutes() > maxShiftMinutes {
		return invalid("shift_end must be after shift_start and at most 16 hours later")
	}
	return nil
}

// maxShiftMinutes is the longest shift the calendar allows, 16 hours.
const maxShiftMinutes = 960

// Minutes is the length of the shift the assignment is on, the whole window (breaks included) as the work rules measure it.
func (f AssignmentFact) Minutes() int { return int(f.End.Sub(f.Start) / time.Minute) }

// LateChange says whether the event that carried the fact was a late change, and which way. A late change is an event, not
// a state: it counts once per event id, whatever version the assignment ends at.
func (f AssignmentFact) LateChange() (LateKind, bool) {
	if !f.Late {
		return "", false
	}
	if f.Present {
		return LateAdded, true
	}
	return LateRemoved, true
}

// Outcome is how an assignment missed: the two the adherence announces.
type Outcome string

// The outcomes of ScheduleAdherenceMissed.
const (
	OutcomeLate   Outcome = "late"
	OutcomeNoShow Outcome = "no_show"
)

// MissFact is what ScheduleAdherenceMissed says of one assignment. It is held per assignment and never reported per
// associate.
type MissFact struct {
	Site      shared.SiteCode
	Shift     shared.ScheduledShiftId
	Associate shared.AssociateId
	Outcome   Outcome
	Version   int64
}

func (MissFact) isFact() {}

// Validate implements Fact.
func (f MissFact) Validate() error {
	if err := checkKey(f.Site, f.Shift, f.Version); err != nil {
		return err
	}
	if !f.Associate.Valid() {
		return invalid("associate_id is not an associate id")
	}
	if f.Outcome != OutcomeLate && f.Outcome != OutcomeNoShow {
		return invalid("outcome must be late or no_show")
	}
	return nil
}

// OfferKind is the kind of a flex offer.
type OfferKind string

// VET is voluntary extra time over a gap, VTO voluntary time off over a surplus.
const (
	KindVET OfferKind = "VET"
	KindVTO OfferKind = "VTO"
)

// maxOfferIDLength bounds the flex offer id a projection keeps.
const maxOfferIDLength = 64

// ReasonFilled is the close reason of an offer whose last head was accepted.
const ReasonFilled = "FILLED"

// OfferFact is what FlexOfferOpened, FlexOfferAccepted and FlexOfferClosed say of one offer, folded into its latest state.
// Closed is true from the closing event on, and Reason is the close reason then (any code: a reason this context adds later
// is kept, not refused).
type OfferFact struct {
	Site     shared.SiteCode
	Offer    string
	Shift    shared.ScheduledShiftId
	Path     shared.QualificationName
	Kind     OfferKind
	Offered  int
	Accepted int
	Closed   bool
	Reason   string
	Version  int64
}

func (OfferFact) isFact() {}

// Validate implements Fact.
func (f OfferFact) Validate() error {
	if err := checkKey(f.Site, f.Shift, f.Version); err != nil {
		return err
	}
	if strings.TrimSpace(f.Offer) == "" || len(f.Offer) > maxOfferIDLength {
		return invalid("flex_offer_id is empty or too long")
	}
	if !f.Path.Valid() {
		return invalid("path is not a path")
	}
	if f.Kind != KindVET && f.Kind != KindVTO {
		return invalid("kind must be VET or VTO")
	}
	if f.Offered < 1 || f.Accepted < 0 || f.Accepted > f.Offered {
		return invalid("heads must satisfy 0 <= accepted <= offered and offered >= 1")
	}
	if f.Closed != (f.Reason != "") {
		return invalid("an offer has a reason exactly when it is closed")
	}
	return nil
}

// Filled reports whether the offer ended with its last head taken.
func (f OfferFact) Filled() bool { return f.Closed && f.Reason == ReasonFilled }

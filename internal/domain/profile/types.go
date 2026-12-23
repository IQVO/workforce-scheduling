// Package profile models the work profile of an associate: where the associate is based, whether
// they are an employee or an agency worker, how many minutes a week they are contracted for and
// which qualifications they hold, each valid between two dates. Pure Go, no I/O; the aggregate never
// reads a clock, every command receives the time and the day it needs. The associate is an opaque
// id: no name, contact detail, pay or free text ever enters the package, and no individual
// performance data either.
package profile

import (
	"errors"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const (
	// MaxContractedWeeklyMinutes is the most minutes a week a contract may name (70 hours).
	MaxContractedWeeklyMinutes = 4200
	// MaxQualifications is the most qualifications one profile holds, expired ones included.
	MaxQualifications = 64
)

// EmploymentType says who employs the associate.
type EmploymentType string

const (
	// Employee is a directly employed associate; the contract has no end date.
	Employee EmploymentType = "EMPLOYEE"
	// Agency is an agency worker; the engagement always has an end date.
	Agency EmploymentType = "AGENCY"
)

// Valid reports whether the type is one of the two known values.
func (e EmploymentType) Valid() bool { return e == Employee || e == Agency }

var (
	// ErrInvalidEmploymentType is returned for an employment type other than EMPLOYEE or AGENCY.
	ErrInvalidEmploymentType = errors.New("employment type must be EMPLOYEE or AGENCY")
	// ErrInvalidContractedMinutes is returned for contracted weekly minutes outside 0..4200.
	ErrInvalidContractedMinutes = errors.New("contracted weekly minutes must be 0..4200")
	// ErrEngagementEndRequired is returned for an agency profile without an engagement end date.
	ErrEngagementEndRequired = errors.New("an agency profile needs an engagement end date")
	// ErrEngagementEndForbidden is returned for an employee profile that names an engagement end date.
	ErrEngagementEndForbidden = errors.New("an employee profile has no engagement end date")
	// ErrInvalidQualificationWindow is returned when a qualification is valid until a day before it is valid from.
	ErrInvalidQualificationWindow = errors.New("a qualification cannot be valid until a day before it is valid from")
	// ErrQualificationExpired is returned when a qualification to grant has expired already at the day of the grant.
	ErrQualificationExpired = errors.New("the qualification has already expired")
	// ErrTooManyQualifications is returned when a 65th distinct qualification would be granted.
	ErrTooManyQualifications = errors.New("a profile holds at most 64 qualifications")
	// ErrQualificationNotHeld is returned when a qualification to revoke is not held.
	ErrQualificationNotHeld = errors.New("the qualification is not held")
	// ErrInvalidInstant is returned when a command is given the zero time.
	ErrInvalidInstant = errors.New("the time of a command must not be the zero time")
	// ErrNoChange is returned when a command would leave the profile as it is.
	ErrNoChange = errors.New("the profile already has that state")
	// ErrInvalidSnapshot is returned when a snapshot breaks an invariant of the aggregate.
	ErrInvalidSnapshot = errors.New("invalid snapshot")
	// ErrProfileExists is returned when a profile for the associate exists already: by the use case that
	// registers one, and by a repository that is asked to insert a second one.
	ErrProfileExists = errors.New("a work profile for that associate already exists")
	// ErrConcurrentUpdate is returned by a repository when a save is based on a version that is no
	// longer the stored one: another writer got there first. It is the very value the calendar
	// returns (shared.ErrConcurrentUpdate).
	ErrConcurrentUpdate = shared.ErrConcurrentUpdate
)

// Contract is the part of a profile that describes the engagement: the home site, the employment
// type, the contracted weekly minutes and, for an agency worker, the day the engagement ends. A zero
// EngagementEndsOn means "no end date".
type Contract struct {
	HomeSite         shared.SiteCode
	Employment       EmploymentType
	WeeklyMinutes    int
	EngagementEndsOn shared.LocalDate
}

// validate checks the contract's invariants.
func (c Contract) validate() error {
	if !c.HomeSite.Valid() {
		return shared.ErrInvalidSiteCode
	}
	if !c.Employment.Valid() {
		return ErrInvalidEmploymentType
	}
	if c.WeeklyMinutes < 0 || c.WeeklyMinutes > MaxContractedWeeklyMinutes {
		return ErrInvalidContractedMinutes
	}
	return c.validateEngagementEnd()
}

func (c Contract) validateEngagementEnd() error {
	if c.Employment == Employee {
		if !c.EngagementEndsOn.IsZero() {
			return ErrEngagementEndForbidden
		}
		return nil
	}
	if c.EngagementEndsOn.IsZero() {
		return ErrEngagementEndRequired
	}
	if !c.EngagementEndsOn.Valid() {
		return shared.ErrInvalidLocalDate
	}
	return nil
}

// Qualification is a qualification an associate holds: its name and the days it is valid, both
// inclusive. A zero ValidUntil means it does not expire.
type Qualification struct {
	Name       shared.QualificationName
	ValidFrom  shared.LocalDate
	ValidUntil shared.LocalDate
}

// validate checks the name and the two dates.
func (q Qualification) validate() error {
	if !q.Name.Valid() {
		return shared.ErrInvalidQualificationName
	}
	if !q.ValidFrom.Valid() {
		return shared.ErrInvalidLocalDate
	}
	if q.ValidUntil.IsZero() {
		return nil
	}
	if !q.ValidUntil.Valid() {
		return shared.ErrInvalidLocalDate
	}
	if q.ValidUntil.Before(q.ValidFrom) {
		return ErrInvalidQualificationWindow
	}
	return nil
}

// HeldOn reports whether the qualification is valid on the day: from ValidFrom to ValidUntil, both
// inclusive. Expiry is derived from the dates, never stored or raised.
func (q Qualification) HeldOn(on shared.LocalDate) bool {
	return !on.Before(q.ValidFrom) && (q.ValidUntil.IsZero() || !on.After(q.ValidUntil))
}

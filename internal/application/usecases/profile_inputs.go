package usecases

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ProfileContractSpec is the contract fields of a command as plain text: the home site, the
// employment type (EMPLOYEE or AGENCY), the contracted minutes a week and the day an agency
// engagement ends (YYYY-MM-DD, empty for an employee).
type ProfileContractSpec struct {
	HomeSite                string
	Employment              string
	ContractedWeeklyMinutes int
	EngagementEndsOn        string
}

// RegisterProfileCmd registers the work profile of an associate.
type RegisterProfileCmd struct {
	AssociateId string
	ProfileContractSpec
}

// ChangeProfileContractCmd replaces the four contract fields of the profile of an associate.
type ChangeProfileContractCmd struct {
	AssociateId string
	ProfileContractSpec
}

// GrantQualificationCmd grants a qualification, or renews its window. ValidFrom and ValidUntil are
// YYYY-MM-DD, both inclusive; ValidUntil is empty for a qualification that does not expire.
type GrantQualificationCmd struct {
	AssociateId   string
	Qualification string
	ValidFrom     string
	ValidUntil    string
}

// ProfileQuery filters a listing of work profiles. Every field narrows when set. Employment is
// EMPLOYEE or AGENCY; QualifiedFor and On (YYYY-MM-DD) go together: the profiles that hold that
// qualification on that day. Limit is 1..MaxListLimit (0 means DefaultListLimit) and Cursor is the
// NextCursor of the previous page.
type ProfileQuery struct {
	Site         string
	Employment   string
	QualifiedFor string
	On           string
	Limit        int
	Cursor       string
}

// QualifiedQuery asks which associates hold a qualification on a day, optionally at one home site.
// Qualification and On are required.
type QualifiedQuery struct {
	Site          string
	Qualification string
	On            string
	Limit         int
	Cursor        string
}

// contract reads the spec into a domain contract; the checks of the values themselves are the
// domain's.
func (c ProfileContractSpec) contract() (profile.Contract, error) {
	site, err := shared.NewSiteCode(c.HomeSite)
	if err != nil {
		return profile.Contract{}, err
	}
	end, err := optionalDay(c.EngagementEndsOn)
	if err != nil {
		return profile.Contract{}, err
	}
	return profile.Contract{
		HomeSite: site, Employment: profile.EmploymentType(c.Employment),
		WeeklyMinutes: c.ContractedWeeklyMinutes, EngagementEndsOn: end,
	}, nil
}

// optionalDay reads a YYYY-MM-DD day; empty text is the zero date, which means "none".
func optionalDay(s string) (shared.LocalDate, error) {
	if s == "" {
		return shared.LocalDate{}, nil
	}
	return shared.ParseLocalDate(s)
}

// qualification reads a grant command into a domain qualification.
func (c GrantQualificationCmd) qualification() (profile.Qualification, error) {
	name, err := shared.NewQualificationName(c.Qualification)
	if err != nil {
		return profile.Qualification{}, err
	}
	from, err := shared.ParseLocalDate(c.ValidFrom)
	if err != nil {
		return profile.Qualification{}, err
	}
	until, err := optionalDay(c.ValidUntil)
	if err != nil {
		return profile.Qualification{}, err
	}
	return profile.Qualification{Name: name, ValidFrom: from, ValidUntil: until}, nil
}

// dayOf is the UTC calendar day of an instant: the "today" a command passes to the aggregate.
func dayOf(now time.Time) shared.LocalDate {
	y, m, d := now.UTC().Date()
	return shared.LocalDate{Year: y, Month: m, Day: d}
}

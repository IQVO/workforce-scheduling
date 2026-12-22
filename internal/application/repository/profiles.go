package repository

import (
	"errors"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrInvalidProfileFilter is returned by a profile repository for a filter it cannot serve: a
// non-positive limit, a qualification without the day it must be valid on, or a day without a
// qualification.
var ErrInvalidProfileFilter = errors.New("repository: invalid profile filter")

// ProfileFilter narrows a listing of work profiles. A zero field narrows nothing, except Limit, which
// must be positive. QualifiedFor and On go together: the listing keeps the profiles that hold that
// qualification (the name compared exactly) on that day, both ends of its window inclusive. The
// listing is ordered by associate id (bytewise) ascending and starts strictly after After.
type ProfileFilter struct {
	Site         shared.SiteCode
	Employment   profile.EmploymentType
	QualifiedFor shared.QualificationName
	On           shared.LocalDate
	After        shared.AssociateId
	Limit        int
}

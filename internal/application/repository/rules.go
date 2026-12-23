package repository

import (
	"errors"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrInvalidRulePolicyFilter is returned by a work rule policy repository for a filter it cannot
// serve: a non-positive limit.
var ErrInvalidRulePolicyFilter = errors.New("repository: invalid work rule policy filter")

// RulePolicyFilter pages a listing of work rule policies: ordered by site (bytewise) ascending and
// strictly after After; Limit must be positive.
type RulePolicyFilter struct {
	After shared.SiteCode
	Limit int
}

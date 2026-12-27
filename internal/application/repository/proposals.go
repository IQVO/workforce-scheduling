package repository

import (
	"errors"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrInvalidProposalQuery is returned by a proposal reader for a query it cannot serve: a non-positive limit, no site, or a
// window that is not two real days in order.
var ErrInvalidProposalQuery = errors.New("repository: invalid proposal query")

// GapQuery asks for the open gaps of a site over the days From to To, both included: the (shift, path) rows of the coverage
// whose shift starts on one of those days and is not cancelled, whose plan is of the site and whose required heads exceed the
// heads already on a roster, draft or published. Paths narrows it to those paths (all of them when empty). The rows come
// back ordered by the day of the shift, its start, its id and the path, at most Limit of them.
type GapQuery struct {
	Site     shared.SiteCode
	From, To shared.LocalDate
	Paths    []shared.QualificationName
	Limit    int
}

// CandidateQuery asks for the associates who may be put on a roster of the site: those based at the site who hold one of the
// paths on at least one day from From to To (the paths in any case when empty). The ids come back in byte order, at most Limit.
type CandidateQuery struct {
	Site     shared.SiteCode
	From, To shared.LocalDate
	Paths    []shared.QualificationName
	Limit    int
}

// CandidatePool is the answer to a CandidateQuery. Cut is true when there were more than Limit; SiteHasAssociates is whether
// any associate at all is based at the site.
type CandidatePool struct {
	Associates        []shared.AssociateId
	Cut               bool
	SiteHasAssociates bool
}

// MaxMinutesAssociates is the most associates one Minutes read takes: the most a proposal reads (proposal.MaxQualified).
const MaxMinutesAssociates = 5000

// ProposalOutcome is what a proposal ended with, counted: no id of an associate or of a shift is in it. Unclassified is true when
// the roster refused a candidate for a reason the proposal does not know (a defect, answered as a 500).
type ProposalOutcome struct {
	Proposed     int
	Unfilled     int
	Truncated    bool
	Unclassified bool
}

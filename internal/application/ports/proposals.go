package ports

import (
	"context"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ProposalStrategy turns the facts of a window into a proposed roster. It is the seam a solver can later replace: the greedy
// that ships (proposal.Generate) and a solver take the same input and answer the same output, and either must answer an
// assignment only if the roster would accept it. An implementation reads no store and no clock.
type ProposalStrategy interface {
	Propose(ctx context.Context, in proposal.Input) (proposal.Output, error)
}

// ProposalReader reads what a proposal is computed from, with the shapes the other readers use: a bounded statement, the ids
// of a batch sorted, never a statement for each associate. Every read is a plain read inside the snapshot of the caller.
type ProposalReader interface {
	// SchedulesOverlapping returns the keys of the schedules of the site that share a day with from..to, in the order of their
	// first day, at most limit of them.
	SchedulesOverlapping(ctx context.Context, site shared.SiteCode, from, to shared.LocalDate, limit int) ([]schedule.ScheduleKey, error)
	// OpenGaps returns the open gaps of the query (see repository.GapQuery), at most q.Limit.
	OpenGaps(ctx context.Context, q repository.GapQuery) ([]proposal.Gap, error)
	// Candidates returns the associates of the query in byte order, at most q.Limit, and whether there were more.
	Candidates(ctx context.Context, q repository.CandidateQuery) (repository.CandidatePool, error)
	// Minutes returns, for each of the associates (at most repository.MaxMinutesAssociates, ids sorted by the caller), the
	// minutes of the assignments they hold, in any schedule of any site, whose shift starts on a day from..to: each assignment
	// counts its whole minutes. An associate with none is absent from the map. It is one statement whatever the number of ids.
	Minutes(ctx context.Context, associates []shared.AssociateId, from, to shared.LocalDate) (map[shared.AssociateId]int, error)
}

// ReadSnapshot runs fn against ONE consistent, read-only view of the store: every read fn makes with the ctx it is handed sees
// the same committed state, and none of them takes a lock or writes. fn's error is returned unchanged.
type ReadSnapshot interface {
	ReadSnapshot(ctx context.Context, fn func(ctx context.Context) error) error
}

// ProposalObserver is told how a proposal ended, in counts only.
type ProposalObserver interface {
	ScheduleProposed(ctx context.Context, outcome repository.ProposalOutcome, err error)
}

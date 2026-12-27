package usecases

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/proposal"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The refusals of a proposal request. A window the roster could never apply is refused before anything is computed.
var (
	// ErrProposalWindowTooLong is returned for a window longer than the limit of days.
	ErrProposalWindowTooLong = errors.New("the window of a proposal is longer than the limit of days")
	// ErrProposalWindowSpansSchedules is returned for a window that is not inside ONE work schedule of the site: the
	// assignments of a proposal are for the schedule that holds the days.
	ErrProposalWindowSpansSchedules = errors.New("the window of a proposal must lie inside one work schedule of the site")
	// ErrProposalTooManyGaps is returned when the site has more open (shift, path) gaps in the window than the limit.
	ErrProposalTooManyGaps = errors.New("the window holds more open gaps than a proposal takes")
	// ErrProposalTooManyPaths is returned for a request that names more paths than the limit.
	ErrProposalTooManyPaths = errors.New("a proposal names more paths than the limit")
	// ErrProposalTooLarge is returned when more associates of the site hold the wanted paths in the window than a proposal
	// reads (proposal.MaxQualified): it never looks at fewer than there are and calls that an answer.
	ErrProposalTooLarge = errors.New("more associates are qualified for the paths of the window than a proposal reads")
)

// ProposalLimits are the bounds of one proposal; a zero field is the default of the domain (proposal.MaxWindowDays and the
// others). They exist as fields so a test can lower one, not as configuration.
type ProposalLimits struct {
	WindowDays, Paths, Gaps, Qualified, Candidates, Evaluations, Work int
}

// maxProposalPaths is the most paths a request may name.
const maxProposalPaths = 20

func (l ProposalLimits) filled() ProposalLimits {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&l.WindowDays, proposal.MaxWindowDays)
	def(&l.Paths, maxProposalPaths)
	def(&l.Gaps, proposal.MaxGaps)
	def(&l.Qualified, proposal.MaxQualified)
	def(&l.Candidates, proposal.MaxCandidates)
	def(&l.Evaluations, proposal.MaxEvaluations)
	def(&l.Work, proposal.MaxWork)
	return l
}

// ProposalDeps are the ports a ProposalService drives. Every one is required: the rules of a roster are judged by the readers,
// and a service without one would propose what the roster then refuses.
type ProposalDeps struct {
	Snapshot     ports.ReadSnapshot
	Reader       ports.ProposalReader
	Schedules    ports.ScheduleRepo
	Roster       ports.RosterFacts
	Profiles     ports.ProfileRepo
	Rules        ports.RulePolicyRepo
	Availability ports.AvailabilityPort
	Strategy     ports.ProposalStrategy
	Clock        ports.Clock
	Limits       ProposalLimits
}

// ProposalService proposes a roster for a window: a read-only computation. It reads every fact in ONE read-only snapshot,
// with a constant number of statements whatever the number of associates, holds no lock while it computes and stores and
// publishes nothing. The answer can be stale by the time it is applied; applying it is safe because the roster's own add
// command judges every assignment again under its own locks.
type ProposalService struct {
	d ProposalDeps
	// Observer, when set, is told how each proposal ended, in counts.
	Observer ports.ProposalObserver
}

// NewProposalService returns a ProposalService over the ports; it panics without one of them.
func NewProposalService(d ProposalDeps) *ProposalService {
	if d.Snapshot == nil || d.Reader == nil || d.Schedules == nil || d.Roster == nil || d.Profiles == nil || d.Rules == nil || d.Availability == nil || d.Strategy == nil || d.Clock == nil {
		panic("usecases: ProposalDeps needs every port: a proposal is judged by the same readers as a roster")
	}
	d.Limits = d.Limits.filled()
	return &ProposalService{d: d}
}

// ProposalCmd asks for a proposal for the days Site From to To (YYYY-MM-DD, both included, the site's local days), narrowed
// to Paths when it names any.
type ProposalCmd struct {
	Site  string
	From  string
	To    string
	Paths []string
}

type proposalRequest struct {
	site     shared.SiteCode
	from, to shared.LocalDate
	paths    []shared.QualificationName
}

func (s *ProposalService) parse(c ProposalCmd) (proposalRequest, error) {
	site, err := shared.NewSiteCode(c.Site)
	if err != nil {
		return proposalRequest{}, err
	}
	from, err := shared.ParseLocalDate(c.From)
	if err != nil {
		return proposalRequest{}, err
	}
	to, err := shared.ParseLocalDate(c.To)
	if err != nil {
		return proposalRequest{}, err
	}
	if to.Before(from) {
		return proposalRequest{}, calendar.ErrInvalidRange
	}
	if from.DaysUntil(to)+1 > s.d.Limits.WindowDays {
		return proposalRequest{}, ErrProposalWindowTooLong
	}
	if len(c.Paths) > s.d.Limits.Paths {
		return proposalRequest{}, ErrProposalTooManyPaths
	}
	paths := make([]shared.QualificationName, 0, len(c.Paths))
	for _, p := range c.Paths {
		name, err := shared.NewQualificationName(p)
		if err != nil {
			return proposalRequest{}, err
		}
		paths = append(paths, name)
	}
	slices.Sort(paths)
	return proposalRequest{site: site, from: from, to: to, paths: slices.Compact(paths)}, nil
}

// Propose computes a proposal. A site with no work schedule that holds the days is ErrScheduleNotFound; a window that is
// not inside one schedule, longer than the limit or over more gaps than the limit is refused with its own error.
func (s *ProposalService) Propose(ctx context.Context, cmd ProposalCmd) (out views.ProposalView, err error) {
	defer func() {
		if s.Observer != nil {
			s.Observer.ScheduleProposed(ctx, repository.ProposalOutcome{Proposed: len(out.Proposed), Unfilled: len(out.Unfilled), Truncated: out.Truncated, Unclassified: errors.Is(err, proposal.ErrUnclassifiedRefusal)}, err)
		}
	}()
	req, err := s.parse(cmd)
	if err != nil {
		return views.ProposalView{}, err
	}
	var in proposal.Input
	var sc *schedule.WorkSchedule
	if err := s.d.Snapshot.ReadSnapshot(ctx, func(ctx context.Context) (err error) {
		in, sc, err = s.read(ctx, req)
		return err
	}); err != nil {
		return views.ProposalView{}, err
	}
	res, err := s.d.Strategy.Propose(ctx, in)
	if err != nil {
		return views.ProposalView{}, err
	}
	return toProposalView(req, sc, res), nil
}

// read gathers, inside the snapshot, everything the strategy needs. The schedule is the one that holds the window; the facts
// are read by the same functions the roster reads them with.
func (s *ProposalService) read(ctx context.Context, req proposalRequest) (proposal.Input, *schedule.WorkSchedule, error) {
	keys, err := s.d.Reader.SchedulesOverlapping(ctx, req.site, req.from, req.to, 2)
	if err != nil {
		return proposal.Input{}, nil, err
	}
	if len(keys) == 0 {
		return proposal.Input{}, nil, fmt.Errorf("%w: no work schedule of the site holds the window", ErrScheduleNotFound)
	}
	if len(keys) > 1 || req.from.Before(keys[0].From) || req.to.After(keys[0].To) {
		return proposal.Input{}, nil, ErrProposalWindowSpansSchedules
	}
	key := keys[0]
	sc, err := s.d.Schedules.Get(ctx, key)
	if err != nil {
		return proposal.Input{}, nil, scheduleNotFound(err, key)
	}
	gaps, err := s.d.Reader.OpenGaps(ctx, repository.GapQuery{Site: req.site, From: req.from, To: req.to, Paths: req.paths, Limit: s.d.Limits.Gaps + 1})
	if err != nil {
		return proposal.Input{}, nil, err
	}
	if len(gaps) > s.d.Limits.Gaps {
		return proposal.Input{}, nil, ErrProposalTooManyGaps
	}
	in := proposal.Input{Schedule: sc.Snapshot(), From: req.from, To: req.to, Gaps: gaps, Now: s.d.Clock.Now(), MaxEvaluations: s.d.Limits.Evaluations, MaxWork: s.d.Limits.Work}
	if len(gaps) == 0 {
		return in, sc, nil
	}
	f, err := s.facts(ctx, key, req, gaps)
	if err != nil {
		return proposal.Input{}, nil, err
	}
	in.Facts, in.Candidates, in.SiteHasAssociates, in.CandidatesCut, in.CutFloor = f.facts, f.candidates, f.siteHasAssociates, f.cut, f.floor
	return in, sc, nil
}

// proposalFacts is what read gathers about the shifts and the associates of the gaps.
type proposalFacts struct {
	facts             schedule.Facts
	candidates        []shared.AssociateId
	siteHasAssociates bool
	cut               bool
	floor             int
}

// facts reads the shifts of the gaps, the policy of the site and the candidates with what the roster judges them by. The
// associates who hold the wanted paths are read as ids only (at most Limits.Qualified: above it the request is refused), their
// minutes in the window in ONE statement, and the ones with the fewest minutes (at most Limits.Candidates) are the ones whose facts
// are read: the cut is made after the ranking, never by id.
func (s *ProposalService) facts(ctx context.Context, key schedule.ScheduleKey, req proposalRequest, gaps []proposal.Gap) (proposalFacts, error) {
	var shiftIds []shared.ScheduledShiftId
	var wanted []shared.QualificationName
	for _, g := range gaps {
		shiftIds = append(shiftIds, g.Shift)
		wanted = append(wanted, g.Path)
	}
	slices.Sort(shiftIds)
	shiftIds = slices.Compact(shiftIds)
	slices.Sort(wanted)
	wanted = slices.Compact(wanted)
	shifts, err := s.d.Roster.Shifts(ctx, shiftIds)
	if err != nil {
		return proposalFacts{}, err
	}
	policy, err := readPolicy(ctx, s.d.Rules, key.Site)
	if err != nil {
		return proposalFacts{}, err
	}
	pool, err := s.d.Reader.Candidates(ctx, repository.CandidateQuery{Site: req.site, From: req.from, To: req.to, Paths: wanted, Limit: s.d.Limits.Qualified})
	if err != nil {
		return proposalFacts{}, err
	}
	if pool.Cut {
		return proposalFacts{}, fmt.Errorf("%w: the limit is %d associates, narrow the window or name fewer paths", ErrProposalTooLarge, s.d.Limits.Qualified)
	}
	minutes, err := s.d.Reader.Minutes(ctx, pool.Associates, req.from, req.to)
	if err != nil {
		return proposalFacts{}, err
	}
	kept, cut, floor := proposal.Select(minutes, pool.Associates, s.d.Limits.Candidates)
	all := span{}
	for _, id := range shiftIds { // every candidate may be put on any of the shifts: judge each over all of them
		if f, ok := shifts[id]; ok {
			all = all.widen(windowOf(f), f.Date)
		}
	}
	spans := make(map[shared.AssociateId]span, len(kept))
	for _, a := range kept {
		spans[a] = all
	}
	assoc, err := factReaders{roster: s.d.Roster, profiles: s.d.Profiles, availability: s.d.Availability}.associateFacts(ctx, key, spans)
	if err != nil {
		return proposalFacts{}, err
	}
	return proposalFacts{facts: schedule.Facts{Shifts: shifts, Associates: assoc, Rules: policy}, candidates: kept, siteHasAssociates: pool.SiteHasAssociates, cut: cut, floor: floor}, nil
}

func toProposalView(req proposalRequest, sc *schedule.WorkSchedule, out proposal.Output) views.ProposalView {
	key := sc.Key()
	v := views.ProposalView{
		Site: req.site.String(), From: req.from.String(), To: req.to.String(), ScheduleFrom: key.From.String(), ScheduleTo: key.To.String(),
		ScheduleStatus: string(sc.Status()), ScheduleVersion: int64(sc.Version()), Truncated: out.Truncated,
		Proposed: make([]views.ProposedView, 0, len(out.Proposed)), Unfilled: make([]views.UnfilledView, 0, len(out.Unfilled)),
	}
	for _, p := range out.Proposed {
		v.Proposed = append(v.Proposed, views.ProposedView{
			AssociateId: p.Associate.String(), ScheduledShiftId: p.Shift.String(), IntendedPath: p.Path.String(), ShiftDate: p.Date.String(),
			ShiftStart: p.Start.UTC().Format(time.RFC3339), ShiftEnd: p.End.UTC().Format(time.RFC3339),
		})
	}
	for _, u := range out.Unfilled {
		v.Unfilled = append(v.Unfilled, views.UnfilledView{
			ScheduledShiftId: u.Shift.String(), PathId: u.Path.String(), Missing: u.Missing, Reason: string(u.Reason), Rule: string(u.Rule),
		})
	}
	return v
}

// GreedyStrategy is the ports.ProposalStrategy that ships: the deterministic greedy of the proposal package.
type GreedyStrategy struct{}

// Propose implements ports.ProposalStrategy.
func (GreedyStrategy) Propose(ctx context.Context, in proposal.Input) (proposal.Output, error) {
	return proposal.Generate(ctx, in)
}

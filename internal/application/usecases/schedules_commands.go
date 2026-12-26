package usecases

import (
	"context"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// AssignCmd puts an associate on a scheduled shift of a schedule. IntendedPath is empty when there is none.
type AssignCmd struct {
	ScheduleRef
	AssociateId      string
	ScheduledShiftId string
	IntendedPath     string
}

// UnassignCmd takes an associate off a scheduled shift of a schedule.
type UnassignCmd struct {
	ScheduleRef
	AssociateId      string
	ScheduledShiftId string
}

func (c AssignCmd) assignment() (schedule.Assignment, error) {
	a, err := ids(c.AssociateId, c.ScheduledShiftId)
	if err != nil {
		return schedule.Assignment{}, err
	}
	a.IntendedPath = ""
	if c.IntendedPath != "" {
		if a.IntendedPath, err = shared.NewQualificationName(c.IntendedPath); err != nil {
			return schedule.Assignment{}, err
		}
	}
	return a, nil
}

func ids(associate, shift string) (schedule.Assignment, error) {
	who, err := shared.NewAssociateId(associate)
	if err != nil {
		return schedule.Assignment{}, err
	}
	sid, err := shared.NewScheduledShiftId(shift)
	if err != nil {
		return schedule.Assignment{}, err
	}
	return schedule.Assignment{Associate: who, Shift: sid}, nil
}

// AssignAssociate puts the associate on the shift. The shift must exist (ports.ErrNotFound otherwise); every other
// refusal is the aggregate's, the first rule the assignment breaks (see schedule.WorkSchedule.Assign), or
// schedule.ErrDoubleBooked from the store when another request booked the associate over the same hours first. An
// assignment that is already there is schedule.ErrAlreadyAssigned.
func (s *ScheduleService) AssignAssociate(ctx context.Context, cmd AssignCmd) (out views.AssignedView, err error) {
	defer func() {
		if s.Observer != nil {
			s.Observer.AssociateAssigned(ctx, err)
		}
	}()
	key, err := cmd.key()
	if err != nil {
		return views.AssignedView{}, err
	}
	a, err := cmd.assignment()
	if err != nil {
		return views.AssignedView{}, err
	}
	err = s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		var err error
		if out, err = s.assignIn(ctx, now, key, a); err != nil {
			return err
		}
		return s.flexAfter(ctx, now, schedule.Entry{Shift: a.Shift, IntendedPath: a.IntendedPath})
	})
	if err != nil {
		return views.AssignedView{}, err
	}
	return out, nil
}

// assignIn is the body of an assignment, inside the unit of work of the caller: it locks the schedule row and then the
// associate (ADR 0018, ranks 2 and 3), judges the assignment by the rules, saves it, recomputes the coverage and the adherence.
// A caller that must also move something else in the same unit, the acceptance of an offer, calls this and not the use case, so
// the rules of an acceptance are the rules of an assignment and are not written twice.
func (s *ScheduleService) assignIn(ctx context.Context, now time.Time, key schedule.ScheduleKey, a schedule.Assignment) (views.AssignedView, error) {
	sc, err := s.d.Schedules.GetForUpdate(ctx, key)
	if err != nil {
		return views.AssignedView{}, scheduleNotFound(err, key)
	}
	loaded := int64(sc.Version())
	// The associate is locked before any fact is read: an approval of time off of the associate that is in flight
	// commits before this reads, or after this commits and then sees the assignment (ADR 0018).
	if err := s.d.Roster.LockAssociates(ctx, []shared.AssociateId{a.Associate}); err != nil {
		return views.AssignedView{}, err
	}
	facts, err := s.assignFacts(ctx, key, a)
	if err != nil {
		return views.AssignedView{}, err
	}
	if err := sc.Assign(a, facts, now); err != nil {
		return views.AssignedView{}, err
	}
	out := toAssignedView(a, facts.Shifts[a.Shift], int64(sc.Version()))
	if err := s.save(ctx, sc, loaded); err != nil {
		return views.AssignedView{}, err
	}
	if err := s.project(ctx, key.Site, now, schedule.Entry{Shift: a.Shift, IntendedPath: a.IntendedPath}); err != nil {
		return views.AssignedView{}, err
	}
	return out, s.d.Adherence.ForSchedule(ctx, key, now)
}

// assignFacts reads the shift, the associate and the policy an assignment is judged by.
func (s *ScheduleService) assignFacts(ctx context.Context, key schedule.ScheduleKey, a schedule.Assignment) (schedule.Facts, error) {
	shifts, err := s.d.Roster.Shifts(ctx, []shared.ScheduledShiftId{a.Shift})
	if err != nil {
		return schedule.Facts{}, err
	}
	shift, ok := shifts[a.Shift]
	if !ok {
		return schedule.Facts{}, fmt.Errorf("%w: scheduled shift %s", ports.ErrNotFound, a.Shift)
	}
	policy, err := s.policyOf(ctx, key.Site)
	if err != nil {
		return schedule.Facts{}, err
	}
	spans := map[shared.AssociateId]span{a.Associate: span{}.widen(windowOf(shift), shift.Date)}
	assoc, err := s.associateFacts(ctx, key, spans)
	if err != nil {
		return schedule.Facts{}, err
	}
	return schedule.Facts{Shifts: shifts, Associates: assoc, Rules: policy}, nil
}

func windowOf(f schedule.ShiftFact) schedule.Window {
	return schedule.Window{Start: f.Window.Start.UTC(), End: f.Window.End.UTC()}
}

// UnassignAssociate takes the associate off the shift. A pair that is not assigned is schedule.ErrNotAssigned. In a
// published schedule it is an amendment and raises AssociateUnscheduled.
func (s *ScheduleService) UnassignAssociate(ctx context.Context, cmd UnassignCmd) (views.ScheduleView, error) {
	key, err := cmd.key()
	if err != nil {
		return views.ScheduleView{}, err
	}
	a, err := ids(cmd.AssociateId, cmd.ScheduledShiftId)
	if err != nil {
		return views.ScheduleView{}, err
	}
	return s.change(ctx, key, s.unassignApply(key, a))
}

// unassignApply is the command of an unassignment, for change and changeIn.
func (s *ScheduleService) unassignApply(key schedule.ScheduleKey, a schedule.Assignment) func(ctx context.Context, sc *schedule.WorkSchedule, now time.Time) ([]schedule.Entry, error) {
	return func(ctx context.Context, sc *schedule.WorkSchedule, now time.Time) ([]schedule.Entry, error) {
		policy, err := s.policyOf(ctx, key.Site)
		if err != nil {
			return nil, err
		}
		removed := entryOf(sc, a.Associate, a.Shift)
		return removed, sc.Unassign(a.Associate, a.Shift, schedule.Facts{Rules: policy}, now)
	}
}

// PublishSchedule publishes the schedule, all or nothing: every assignment is judged again against the facts of
// this moment, and a roster that breaks a rule is refused whole with a *schedule.NotPublishableError that lists the
// violations. A published schedule is schedule.ErrAlreadyPublished.
func (s *ScheduleService) PublishSchedule(ctx context.Context, ref ScheduleRef) (views.ScheduleView, error) {
	return s.PublishScheduleInitiatedBy(ctx, ref, shared.Initiator{})
}

// PublishScheduleInitiatedBy is PublishSchedule for a call an agent made: the SchedulePublished event carries the
// initiator. The zero Initiator is PublishSchedule (nothing is stamped), which is what the REST adapter runs.
func (s *ScheduleService) PublishScheduleInitiatedBy(ctx context.Context, ref ScheduleRef, by shared.Initiator) (out views.ScheduleView, err error) {
	defer func() {
		if s.Observer != nil {
			s.Observer.SchedulePublished(ctx, err)
		}
	}()
	key, err := ref.key()
	if err != nil {
		return views.ScheduleView{}, err
	}
	return s.change(ctx, key, func(ctx context.Context, sc *schedule.WorkSchedule, now time.Time) ([]schedule.Entry, error) {
		facts, err := s.rosterFacts(ctx, sc)
		if err != nil {
			return nil, err
		}
		return sc.Entries(), sc.PublishBy(facts, now, by)
	})
}

// rosterFacts reads the shifts, the associates and the policy of the whole roster.
func (s *ScheduleService) rosterFacts(ctx context.Context, sc *schedule.WorkSchedule) (schedule.Facts, error) {
	entries := sc.Entries()
	// The publication holds the lock of the time off decisions, shared, before any fact is read (ADR 0018): an approval of
	// time off in flight commits before the facts are read, or waits for this publication and then finds the assignments
	// published. One lock whatever the size of the roster: a lock for each associate would fill the lock table of the cluster.
	if err := s.d.Roster.LockForPublication(ctx); err != nil {
		return schedule.Facts{}, err
	}
	shiftIds := make([]shared.ScheduledShiftId, 0, len(entries))
	for _, e := range entries {
		shiftIds = append(shiftIds, e.Shift)
	}
	shifts, err := s.d.Roster.Shifts(ctx, shiftIds)
	if err != nil {
		return schedule.Facts{}, err
	}
	spans := map[shared.AssociateId]span{}
	for _, e := range entries {
		w := e.Window
		if f, ok := shifts[e.Shift]; ok {
			w = windowOf(f)
		}
		spans[e.Associate] = spans[e.Associate].widen(w, e.Date)
	}
	assoc, err := s.associateFacts(ctx, sc.Key(), spans)
	if err != nil {
		return schedule.Facts{}, err
	}
	policy, err := s.policyOf(ctx, sc.Key().Site)
	if err != nil {
		return schedule.Facts{}, err
	}
	return schedule.Facts{Shifts: shifts, Associates: assoc, Rules: policy}, nil
}

// entryOf returns the assignment of the associate to the shift as a slice of at most one, empty when there is none.
func entryOf(sc *schedule.WorkSchedule, who shared.AssociateId, shift shared.ScheduledShiftId) []schedule.Entry {
	for _, e := range sc.Entries() {
		if e.Associate == who && e.Shift == shift {
			return []schedule.Entry{e}
		}
	}
	return nil
}

// change loads the schedule under lock, applies the command, saves it over the version it loaded with its
// events, recomputes the coverage of the entries the command touched (the ones it returns) and answers the
// schedule; a refused command saves and appends nothing.
func (s *ScheduleService) change(ctx context.Context, key schedule.ScheduleKey, apply func(ctx context.Context, sc *schedule.WorkSchedule, now time.Time) ([]schedule.Entry, error)) (views.ScheduleView, error) {
	var out views.ScheduleView
	err := s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		v, touched, err := s.changeIn(ctx, now, key, apply)
		if err != nil {
			return err
		}
		out = v
		return s.flexAfter(ctx, now, touched...)
	})
	if err != nil {
		return views.ScheduleView{}, err
	}
	return out, nil
}

// changeIn is the body of change inside the unit of work of the caller, which also gets the entries the command touched: it
// locks the schedule row, applies the command, saves, recomputes the coverage and the adherence (ranks 2 and 5 of ADR 0018).
func (s *ScheduleService) changeIn(ctx context.Context, now time.Time, key schedule.ScheduleKey, apply func(ctx context.Context, sc *schedule.WorkSchedule, now time.Time) ([]schedule.Entry, error)) (views.ScheduleView, []schedule.Entry, error) {
	sc, err := s.d.Schedules.GetForUpdate(ctx, key)
	if err != nil {
		return views.ScheduleView{}, nil, scheduleNotFound(err, key)
	}
	loaded := int64(sc.Version())
	touched, err := apply(ctx, sc, now)
	if err != nil {
		return views.ScheduleView{}, nil, err
	}
	if err := s.save(ctx, sc, loaded); err != nil {
		return views.ScheduleView{}, nil, err
	}
	if err := s.project(ctx, key.Site, now, touched...); err != nil {
		return views.ScheduleView{}, nil, err
	}
	if err := s.d.Adherence.ForSchedule(ctx, key, now); err != nil {
		return views.ScheduleView{}, nil, err
	}
	cancelled, err := s.d.Roster.CancelledAssignments(ctx, []schedule.ScheduleKey{key})
	if err != nil {
		return views.ScheduleView{}, nil, err
	}
	return toScheduleView(sc, cancelled[key]), touched, nil
}

// flexAfter closes the open flex offers the entries' coverage no longer supports, in the unit of work of the change that
// moved the coverage, at the last rank of the lock order (ADR 0019). It does nothing when no closer is wired.
func (s *ScheduleService) flexAfter(ctx context.Context, now time.Time, entries ...schedule.Entry) error {
	if s.d.Flex == nil {
		return nil
	}
	var keys []flex.Key
	for _, e := range entries {
		if e.IntendedPath != "" {
			keys = append(keys, flex.Key{Shift: e.Shift, Path: e.IntendedPath})
		}
	}
	return s.d.Flex.AfterCoverage(ctx, now, keys)
}

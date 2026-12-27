package usecases

import (
	"context"
	"errors"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ScheduleDeps are the ports a ScheduleService drives.
type ScheduleDeps struct {
	Schedules ports.ScheduleRepo
	// Roster, Profiles, Rules and Availability are read, never written: they are the facts the rules of a roster
	// are judged by. Every one is required: a Service without one would silently stop enforcing a rule.
	Roster       ports.RosterFacts
	Profiles     ports.ProfileRepo
	Rules        ports.RulePolicyRepo
	Availability ports.AvailabilityPort
	UoW          ports.UnitOfWork
	Clock        ports.Clock
	Events       ports.EventSink
	// Coverage recomputes the coverage rows a change of the roster makes stale, in the same unit of work as the
	// change. It is required: a Service without it would silently stop projecting the coverage.
	Coverage ports.CoverageProjector
	// Adherence recomputes the adherence rows of a published roster when it publishes or is amended, in the same unit
	// of work. It is required for the same reason: a Service without it would silently stop projecting the adherence.
	Adherence *AdherenceProjector
	// Flex closes the open flex offers a change of the coverage leaves without support, in the same unit of work, as the last
	// step of the change (ADR 0019). It is optional so that a service without flex offers stays what it was; the composition
	// of both binaries sets it and a test holds that it does.
	Flex *FlexCloser
}

// ScheduleService holds the use cases of the roster: open a schedule, assign an associate to a shift, remove
// one, publish it, and read and list the schedules. A command reads the clock once, runs in one unit of work,
// loads the schedule under lock, fetches the facts the rules need with plain reads, calls the aggregate, saves
// it over the version it loaded and appends the events it raised in the same unit; a command the aggregate
// refuses saves nothing and appends nothing. The domain never reads a repository: it gets the facts as values.
type ScheduleService struct {
	d ScheduleDeps
	// Observer, when set, is told how each assignment and publication ended.
	Observer ports.ScheduleObserver
}

// NewScheduleService returns a ScheduleService over the ports; it panics without one of the fact readers.
func NewScheduleService(d ScheduleDeps) *ScheduleService {
	if d.Roster == nil || d.Profiles == nil || d.Rules == nil || d.Availability == nil {
		panic("usecases: ScheduleDeps needs the roster, profile, rule policy and availability readers: the rules of a roster are judged by them")
	}
	if d.Coverage == nil {
		panic("usecases: ScheduleDeps needs the coverage projector: a change of the roster moves the coverage")
	}
	if d.Adherence == nil {
		panic("usecases: ScheduleDeps needs the adherence projector: a publication and an amendment move the adherence")
	}
	return &ScheduleService{d: d}
}

// ScheduleRef names a schedule: the site and the first and the last day of its period, YYYY-MM-DD.
type ScheduleRef struct {
	Site string
	From string
	To   string
}

func (r ScheduleRef) key() (schedule.ScheduleKey, error) {
	site, err := shared.NewSiteCode(r.Site)
	if err != nil {
		return schedule.ScheduleKey{}, err
	}
	from, err := shared.ParseLocalDate(r.From)
	if err != nil {
		return schedule.ScheduleKey{}, err
	}
	to, err := shared.ParseLocalDate(r.To)
	if err != nil {
		return schedule.ScheduleKey{}, err
	}
	key := schedule.ScheduleKey{Site: site, From: from, To: to}
	return key, key.Validate()
}

// ErrScheduleNotFound is the miss of a schedule. It is also ports.ErrNotFound (errors.Is is true for both), so a
// caller that must tell a schedule from a shift or a profile, as the REST adapter does, can.
var ErrScheduleNotFound = errors.New("no such work schedule")

type scheduleMissing struct{ key schedule.ScheduleKey }

func (e scheduleMissing) Error() string { return "work schedule " + e.key.String() + " was not found" }

// Unwrap lets errors.Is find both sentinels.
func (e scheduleMissing) Unwrap() []error { return []error{ErrScheduleNotFound, ports.ErrNotFound} }

func scheduleNotFound(err error, key schedule.ScheduleKey) error {
	if errors.Is(err, ports.ErrNotFound) {
		return scheduleMissing{key: key}
	}
	return err
}

// inUnit reads the clock once and runs fn inside one unit of work with that time.
func (s *ScheduleService) inUnit(ctx context.Context, fn func(ctx context.Context, now time.Time) error) error {
	now := s.d.Clock.Now()
	return s.d.UoW.Do(ctx, func(ctx context.Context) error { return fn(ctx, now) })
}

// save saves the schedule over the version the caller loaded (0 for a new one) and appends the events it
// raised, both inside the caller's unit of work.
func (s *ScheduleService) save(ctx context.Context, sc *schedule.WorkSchedule, loaded int64) error {
	if err := s.d.Schedules.Save(ctx, sc, loaded); err != nil {
		return err
	}
	var evs []calendar.Event
	for _, ev := range sc.PullEvents() {
		evs = append(evs, ev)
	}
	if len(evs) == 0 {
		return nil
	}
	return s.d.Events.Append(ctx, evs...)
}

// project recomputes the coverage rows the entries of a roster feed (the entries that name an intended path) and puts
// the events of the gaps that are news on the outbox, inside the caller's unit of work and after the events of the
// roster itself.
func (s *ScheduleService) project(ctx context.Context, site shared.SiteCode, at time.Time, entries ...schedule.Entry) error {
	var targets []coverage.Target
	for _, e := range entries {
		if e.IntendedPath != "" {
			targets = append(targets, coverage.Target{Key: coverage.Key{Shift: e.Shift, Path: e.IntendedPath}, Site: site})
		}
	}
	return refreshAndAppend(ctx, s.d.Coverage, s.d.Events, targets, at)
}

// OpenSchedule opens a draft schedule for a site and a period of 1 to 42 days. A schedule with that very key is
// schedule.ErrScheduleExists and one whose period overlaps another of the site is schedule.ErrScheduleOverlaps.
func (s *ScheduleService) OpenSchedule(ctx context.Context, ref ScheduleRef) (views.ScheduleView, error) {
	key, err := ref.key()
	if err != nil {
		return views.ScheduleView{}, err
	}
	var out views.ScheduleView
	err = s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		sc, err := schedule.Open(key, now)
		if err != nil {
			return err
		}
		out = toScheduleView(sc, 0)
		return s.save(ctx, sc, 0)
	})
	if err != nil {
		return views.ScheduleView{}, err
	}
	return out, nil
}

// GetSchedule returns one schedule with its assignments, or ErrScheduleNotFound.
func (s *ScheduleService) GetSchedule(ctx context.Context, ref ScheduleRef) (views.ScheduleDetailView, error) {
	key, err := ref.key()
	if err != nil {
		return views.ScheduleDetailView{}, err
	}
	sc, err := s.d.Schedules.Get(ctx, key)
	if err != nil {
		return views.ScheduleDetailView{}, scheduleNotFound(err, key)
	}
	cancelled, err := s.d.Roster.CancelledAssignments(ctx, []schedule.ScheduleKey{key})
	if err != nil {
		return views.ScheduleDetailView{}, err
	}
	return toScheduleDetail(sc, cancelled[key]), nil
}

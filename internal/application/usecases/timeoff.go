package usecases

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// TimeOffDeps are the ports a TimeOffService drives.
type TimeOffDeps struct {
	Requests ports.TimeOffRepo
	// Roster is read, and its LockAssociates taken, by an approval: the assignments of published schedules inside the
	// window decide whether it may be approved. It is required: a service without it would approve over a roster.
	Roster ports.RosterFacts
	UoW    ports.UnitOfWork
	Clock  ports.Clock
	Ids    ports.TimeOffIds
	Events ports.EventSink
}

// TimeOffService holds the use cases of the time off requests: request, approve, decline, cancel, get and list. A command
// reads the clock once, runs in one unit of work, loads the request under lock, calls the aggregate, saves it over the
// version it loaded and appends the events it raised in the same unit; a command the aggregate refuses saves nothing and
// appends nothing.
type TimeOffService struct{ d TimeOffDeps }

// NewTimeOffService returns a TimeOffService over the ports; it panics without the roster facts.
func NewTimeOffService(d TimeOffDeps) *TimeOffService {
	if d.Roster == nil {
		panic("usecases: TimeOffDeps needs the roster facts: an approval is judged by the published assignments")
	}
	return &TimeOffService{d: d}
}

// ErrTimeOffNotFound is the miss of a request. It is also ports.ErrNotFound (errors.Is is true for both), so the REST edge
// can tell a request from a shift or a profile.
var ErrTimeOffNotFound = errors.New("no such time off request")

type timeOffMissing struct{ id timeoff.Id }

func (e timeOffMissing) Error() string { return "time off request " + e.id.String() + " was not found" }

// Unwrap lets errors.Is find both sentinels.
func (e timeOffMissing) Unwrap() []error { return []error{ErrTimeOffNotFound, ports.ErrNotFound} }

func timeOffNotFound(err error, id timeoff.Id) error {
	if errors.Is(err, ports.ErrNotFound) {
		return timeOffMissing{id: id}
	}
	return err
}

// RequestTimeOffCmd asks for time off at a site. The window is written one of two ways, never both: as dates, FromDate and
// ToDate (YYYY-MM-DD, both included) in the Zone (an IANA name) the site works in, or as instants, Start and End (RFC 3339,
// the end excluded, whole minutes). Reason is a code of the closed list.
type RequestTimeOffCmd struct {
	Site        string
	AssociateId string
	Reason      string
	Zone        string
	FromDate    string
	ToDate      string
	Start       string
	End         string
}

// window reads the window of the command: the dates with the zone or the two instants.
func (c RequestTimeOffCmd) window() (timeoff.Window, error) {
	dates := c.FromDate != "" || c.ToDate != "" || c.Zone != ""
	instants := c.Start != "" || c.End != ""
	switch {
	case dates == instants:
		return timeoff.Window{}, fmt.Errorf("%w: write the window as from_date, to_date and zone, or as from and to, not both and not neither", timeoff.ErrInvalidWindow)
	case instants:
		start, err := time.Parse(time.RFC3339, c.Start)
		if err != nil {
			return timeoff.Window{}, fmt.Errorf("%w: from must be an RFC 3339 instant", timeoff.ErrInvalidWindow)
		}
		end, err := time.Parse(time.RFC3339, c.End)
		if err != nil {
			return timeoff.Window{}, fmt.Errorf("%w: to must be an RFC 3339 instant", timeoff.ErrInvalidWindow)
		}
		return timeoff.InstantWindow(start, end)
	}
	from, err := shared.ParseLocalDate(c.FromDate)
	if err != nil {
		return timeoff.Window{}, err
	}
	to, err := shared.ParseLocalDate(c.ToDate)
	if err != nil {
		return timeoff.Window{}, err
	}
	return timeoff.DateWindow(c.Zone, from, to)
}

// RequestTimeOff makes a request in the state REQUESTED. It blocks nothing and raises no event.
func (s *TimeOffService) RequestTimeOff(ctx context.Context, cmd RequestTimeOffCmd) (views.TimeOffView, error) {
	site, err := shared.NewSiteCode(cmd.Site)
	if err != nil {
		return views.TimeOffView{}, err
	}
	who, err := shared.NewAssociateId(cmd.AssociateId)
	if err != nil {
		return views.TimeOffView{}, err
	}
	reason, err := timeoff.ParseReason(cmd.Reason)
	if err != nil {
		return views.TimeOffView{}, err
	}
	window, err := cmd.window()
	if err != nil {
		return views.TimeOffView{}, err
	}
	var out views.TimeOffView
	err = s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		r, err := timeoff.Submit(s.d.Ids.NewTimeOffId(), site, who, window, reason, now)
		if err != nil {
			return err
		}
		out = toTimeOffView(r)
		return s.save(ctx, r, 0)
	})
	if err != nil {
		return views.TimeOffView{}, err
	}
	return out, nil
}

// ApproveTimeOff approves a REQUESTED request. The associate is locked first (the lock an assignment takes), then the
// assignments of published schedules inside the window are read: with any, the approval is refused whole with a
// *timeoff.OverlapsScheduleError that names them and the planner removes them first. From the moment the approval commits
// the roster refuses an assignment inside the window, and an assignment that committed before it was seen here.
func (s *TimeOffService) ApproveTimeOff(ctx context.Context, id string) (views.TimeOffView, error) {
	return s.decide(ctx, id, func(ctx context.Context, r *timeoff.Request, now time.Time) error {
		if !timeoff.Allows(r.State(), timeoff.StateApproved) {
			return r.Approve(timeoff.Facts{}, now) // the refusal of the state, without taking a lock for nothing
		}
		// The lock of the associate first (against the assignments), then the lock of the decisions, exclusive (against the
		// publications), always in this order (ADR 0018).
		if err := s.d.Roster.LockAssociates(ctx, []shared.AssociateId{r.Associate()}); err != nil {
			return err
		}
		if err := s.d.Roster.LockForApproval(ctx); err != nil {
			return err
		}
		refs, total, err := s.d.Roster.PublishedAssignments(ctx, r.Associate(), r.Window(), timeoff.MaxListedAssignments)
		if err != nil {
			return err
		}
		return r.Approve(timeoff.Facts{Assignments: refs, Total: total}, now)
	})
}

// DeclineTimeOff refuses a REQUESTED request.
func (s *TimeOffService) DeclineTimeOff(ctx context.Context, id string) (views.TimeOffView, error) {
	return s.decide(ctx, id, func(_ context.Context, r *timeoff.Request, now time.Time) error { return r.Decline(now) })
}

// CancelTimeOff withdraws a REQUESTED or APPROVED request. The roster is free of it as soon as the cancellation commits.
func (s *TimeOffService) CancelTimeOff(ctx context.Context, id string) (views.TimeOffView, error) {
	return s.decide(ctx, id, func(_ context.Context, r *timeoff.Request, now time.Time) error { return r.Cancel(now) })
}

// decide loads the request under lock, applies the decision, saves it over the version it loaded with its events and
// answers it; a refused decision saves and appends nothing.
func (s *TimeOffService) decide(ctx context.Context, rawId string, apply func(ctx context.Context, r *timeoff.Request, now time.Time) error) (views.TimeOffView, error) {
	id, err := timeoff.NewId(rawId)
	if err != nil {
		return views.TimeOffView{}, err
	}
	var out views.TimeOffView
	err = s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		r, err := s.d.Requests.GetForUpdate(ctx, id)
		if err != nil {
			return timeOffNotFound(err, id)
		}
		loaded := int64(r.Version())
		if err := apply(ctx, r, now); err != nil {
			return err
		}
		out = toTimeOffView(r)
		return s.save(ctx, r, loaded)
	})
	if err != nil {
		return views.TimeOffView{}, err
	}
	return out, nil
}

// inUnit reads the clock once and runs fn inside one unit of work with that time.
func (s *TimeOffService) inUnit(ctx context.Context, fn func(ctx context.Context, now time.Time) error) error {
	now := s.d.Clock.Now()
	return s.d.UoW.Do(ctx, func(ctx context.Context) error { return fn(ctx, now) })
}

// save saves the request over the version the caller loaded (0 for a new one) and appends the events it raised, both
// inside the caller's unit of work.
func (s *TimeOffService) save(ctx context.Context, r *timeoff.Request, loaded int64) error {
	if err := s.d.Requests.Save(ctx, r, loaded); err != nil {
		return err
	}
	pending := r.PullEvents()
	if len(pending) == 0 {
		return nil
	}
	evs := make([]calendar.Event, 0, len(pending))
	for _, ev := range pending {
		evs = append(evs, ev)
	}
	return s.d.Events.Append(ctx, evs...)
}

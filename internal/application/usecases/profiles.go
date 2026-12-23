package usecases

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ProfileDeps are the ports a ProfileService drives.
type ProfileDeps struct {
	Profiles ports.ProfileRepo
	UoW      ports.UnitOfWork
	Clock    ports.Clock
	Events   ports.EventSink
}

// ProfileService holds the use cases of the work profile: register it, change its contract, grant
// and revoke qualifications, and read and list profiles. Every command reads the clock once, runs
// in one unit of work, loads the profile under lock, calls the aggregate, saves it and appends the
// events it raised in the same unit; a command the aggregate refuses saves nothing and appends
// nothing. Queries return views, never domain types.
type ProfileService struct{ d ProfileDeps }

// NewProfileService returns a ProfileService over the ports.
func NewProfileService(d ProfileDeps) *ProfileService { return &ProfileService{d: d} }

// inUnit reads the clock once and runs fn inside one unit of work with that time.
func (s *ProfileService) inUnit(ctx context.Context, fn func(ctx context.Context, now time.Time) error) error {
	now := s.d.Clock.Now()
	return s.d.UoW.Do(ctx, func(ctx context.Context) error { return fn(ctx, now) })
}

// save saves the profile over the version the caller loaded (0 for a new one) and appends the events
// it raised, both inside the caller's unit of work.
func (s *ProfileService) save(ctx context.Context, p *profile.WorkProfile, loaded int64) error {
	if err := s.d.Profiles.Save(ctx, p, loaded); err != nil {
		return err
	}
	evs := sinkEvents(p.PullEvents())
	if len(evs) == 0 {
		return nil
	}
	return s.d.Events.Append(ctx, evs...)
}

func profileWhat(id shared.AssociateId) string { return "work profile " + id.String() }

// RegisterProfile registers the work profile of an associate. A profile that exists already is
// profile.ErrProfileExists.
func (s *ProfileService) RegisterProfile(ctx context.Context, cmd RegisterProfileCmd) (views.WorkProfileView, error) {
	id, err := shared.NewAssociateId(cmd.AssociateId)
	if err != nil {
		return views.WorkProfileView{}, err
	}
	c, err := cmd.contract()
	if err != nil {
		return views.WorkProfileView{}, err
	}
	var out views.WorkProfileView
	err = s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		if err := s.requireAbsent(ctx, id); err != nil {
			return err
		}
		p, err := profile.Register(now, id, c)
		if err != nil {
			return err
		}
		out = toProfileView(p)
		return s.save(ctx, p, 0)
	})
	if err != nil {
		return views.WorkProfileView{}, err
	}
	return out, nil
}

// requireAbsent refuses an associate that has a profile already.
func (s *ProfileService) requireAbsent(ctx context.Context, id shared.AssociateId) error {
	_, err := s.d.Profiles.GetForUpdate(ctx, id)
	switch {
	case err == nil:
		return fmt.Errorf("%w: %s", profile.ErrProfileExists, id)
	case errors.Is(err, ports.ErrNotFound):
		return nil
	default:
		return err
	}
}

// ChangeProfileContract replaces the home site, employment type, contracted weekly minutes and
// engagement end date of a profile. A contract equal to the current one is profile.ErrNoChange.
func (s *ProfileService) ChangeProfileContract(ctx context.Context, cmd ChangeProfileContractCmd) (views.WorkProfileView, error) {
	id, err := shared.NewAssociateId(cmd.AssociateId)
	if err != nil {
		return views.WorkProfileView{}, err
	}
	c, err := cmd.contract()
	if err != nil {
		return views.WorkProfileView{}, err
	}
	return s.change(ctx, id, func(now time.Time, p *profile.WorkProfile) error {
		return p.ChangeContract(now, c)
	})
}

// GrantQualification grants a qualification to an associate or renews its window. The day it is
// judged against is the UTC day of the clock: a qualification that ended before it is
// profile.ErrQualificationExpired.
func (s *ProfileService) GrantQualification(ctx context.Context, cmd GrantQualificationCmd) (views.WorkProfileView, error) {
	id, err := shared.NewAssociateId(cmd.AssociateId)
	if err != nil {
		return views.WorkProfileView{}, err
	}
	q, err := cmd.qualification()
	if err != nil {
		return views.WorkProfileView{}, err
	}
	return s.change(ctx, id, func(now time.Time, p *profile.WorkProfile) error {
		return p.GrantQualification(now, dayOf(now), q)
	})
}

// RevokeQualification takes a qualification away from an associate. A qualification that is not
// held is profile.ErrQualificationNotHeld.
func (s *ProfileService) RevokeQualification(ctx context.Context, associateId, qualification string) (views.WorkProfileView, error) {
	id, err := shared.NewAssociateId(associateId)
	if err != nil {
		return views.WorkProfileView{}, err
	}
	name, err := shared.NewQualificationName(qualification)
	if err != nil {
		return views.WorkProfileView{}, err
	}
	return s.change(ctx, id, func(now time.Time, p *profile.WorkProfile) error {
		return p.RevokeQualification(now, name)
	})
}

// change loads the profile under lock, applies the command and saves it over the version it loaded
// with its events; a refused command saves and appends nothing.
func (s *ProfileService) change(ctx context.Context, id shared.AssociateId, apply func(now time.Time, p *profile.WorkProfile) error) (views.WorkProfileView, error) {
	var out views.WorkProfileView
	err := s.inUnit(ctx, func(ctx context.Context, now time.Time) error {
		p, err := s.d.Profiles.GetForUpdate(ctx, id)
		if err != nil {
			return notFound(err, profileWhat(id))
		}
		loaded := int64(p.Version())
		if err := apply(now, p); err != nil {
			return err
		}
		out = toProfileView(p)
		return s.save(ctx, p, loaded)
	})
	if err != nil {
		return views.WorkProfileView{}, err
	}
	return out, nil
}

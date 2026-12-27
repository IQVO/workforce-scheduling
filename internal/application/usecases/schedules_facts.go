package usecases

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// bookingReach is how many days either side of the days being judged the bookings of other schedules are read
// for: a run of days longer than the 31 the policy allows is refused whatever lies beyond it, and rest and the
// ISO week reach less far.
const bookingReach = 32

// policyOf reads the policy of the site, nil when it has none.
func (s *ScheduleService) policyOf(ctx context.Context, site shared.SiteCode) (*rules.Rules, error) {
	return readPolicy(ctx, s.d.Rules, site)
}

// readPolicy is policyOf for any reader of the policies: a roster and a proposal judge by the same one.
func readPolicy(ctx context.Context, repo ports.RulePolicyRepo, site shared.SiteCode) (*rules.Rules, error) {
	p, err := repo.Get(ctx, site)
	if errors.Is(err, ports.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r := p.Rules()
	return &r, nil
}

// span is the stretch of time an associate is judged over: from the earliest start to the latest end.
type span struct {
	window schedule.Window
	from   shared.LocalDate
	to     shared.LocalDate
}

func (sp span) widen(w schedule.Window, day shared.LocalDate) span {
	if sp.window.Start.IsZero() || w.Start.Before(sp.window.Start) {
		sp.window.Start = w.Start
	}
	if w.End.After(sp.window.End) {
		sp.window.End = w.End
	}
	if sp.from.IsZero() || day.Before(sp.from) {
		sp.from = day
	}
	if sp.to.IsZero() || day.After(sp.to) {
		sp.to = day
	}
	return sp
}

// widest is the span of time that holds every span: the earliest start and the latest end.
func widest(spans map[shared.AssociateId]span) (time.Time, time.Time) {
	var from, to time.Time
	for _, sp := range spans {
		if from.IsZero() || sp.window.Start.Before(from) {
			from = sp.window.Start
		}
		if sp.window.End.After(to) {
			to = sp.window.End
		}
	}
	return from, to
}

// associateFacts reads, for each associate and the span it is judged over, the profile (all of them in one read; an associate with none is
// left out, which the domain reads as ErrNoProfile), the bookings in the other schedules, the windows it
// cannot work and the windows of its approved time off.
func (s *ScheduleService) associateFacts(ctx context.Context, key schedule.ScheduleKey, spans map[shared.AssociateId]span) (map[shared.AssociateId]schedule.AssociateFact, error) {
	return factReaders{roster: s.d.Roster, profiles: s.d.Profiles, availability: s.d.Availability}.associateFacts(ctx, key, spans)
}

// factReaders are the ports the facts about associates are read through. The roster and a proposal read them with this one
// function, so what a proposal is judged by is what the roster judges the same assignment by.
type factReaders struct {
	roster       ports.RosterFacts
	profiles     ports.ProfileRepo
	availability ports.AvailabilityPort
}

func (f factReaders) associateFacts(ctx context.Context, key schedule.ScheduleKey, spans map[shared.AssociateId]span) (map[shared.AssociateId]schedule.AssociateFact, error) {
	out := make(map[shared.AssociateId]schedule.AssociateFact, len(spans))
	if len(spans) == 0 {
		return out, nil
	}
	ids := make([]shared.AssociateId, 0, len(spans))
	var first, last shared.LocalDate
	for a, sp := range spans {
		ids = append(ids, a)
		if first.IsZero() || sp.from.Before(first) {
			first = sp.from
		}
		if last.IsZero() || sp.to.After(last) {
			last = sp.to
		}
	}
	slices.Sort(ids)
	bookings, err := f.roster.Bookings(ctx, ids, first.AddDays(-bookingReach), last.AddDays(bookingReach), key)
	if err != nil {
		return nil, err
	}
	profiles, err := f.profiles.GetMany(ctx, ids)
	if err != nil {
		return nil, err
	}
	from, to := widest(spans)
	timeOff, err := f.roster.ApprovedTimeOff(ctx, ids, from, to)
	if err != nil {
		return nil, err
	}
	for _, a := range ids {
		p, ok := profiles[a]
		if !ok {
			continue
		}
		blocked, err := f.availability.Blocked(ctx, a, spans[a].window.Start, spans[a].window.End)
		if err != nil {
			return nil, err
		}
		out[a] = schedule.AssociateFact{HomeSite: p.HomeSite(), Qualifications: p.Qualifications(), Others: bookings[a], Blocked: blocked, TimeOff: timeOff[a]}
	}
	return out, nil
}

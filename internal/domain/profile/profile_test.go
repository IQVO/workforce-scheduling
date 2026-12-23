package profile_test

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestRegisterBuildsAVersionOneProfileWithoutEvents(t *testing.T) {
	p, err := profile.Register(t0, assoc(t, "A100"), employee())
	if err != nil {
		t.Fatal(err)
	}
	if p.AssociateId() != "A100" || p.HomeSite() != "WH1" || p.Employment() != profile.Employee || p.ContractedWeeklyMinutes() != 2400 {
		t.Errorf("fields: %v %v %v %v", p.AssociateId(), p.HomeSite(), p.Employment(), p.ContractedWeeklyMinutes())
	}
	if !p.EngagementEndsOn().IsZero() || p.Version() != 1 || !p.RegisteredAt().Equal(t0) || !p.UpdatedAt().Equal(t0) {
		t.Errorf("state: %v v%d %v %v", p.EngagementEndsOn(), p.Version(), p.RegisteredAt(), p.UpdatedAt())
	}
	if len(p.Qualifications()) != 0 || p.PullEvents() != nil {
		t.Errorf("a new profile has no qualifications and no events")
	}
	if !reflect.DeepEqual(p.Contract(), employee()) {
		t.Errorf("Contract = %+v", p.Contract())
	}
}

func TestRegisterAnAgencyWorker(t *testing.T) {
	p, err := profile.Register(t0, assoc(t, "AG1"), agency(t))
	if err != nil {
		t.Fatal(err)
	}
	if p.Employment() != profile.Agency || p.EngagementEndsOn().String() != "2027-03-31" || p.ContractedWeeklyMinutes() != 0 {
		t.Errorf("agency profile: %+v", p.Contract())
	}
}

func TestRegisterRefusals(t *testing.T) {
	cases := []struct {
		name   string
		id     shared.AssociateId
		now    time.Time
		mutate func(*profile.Contract)
		want   error
	}{
		{"blank associate", "", t0, nil, shared.ErrInvalidAssociateId},
		{"untrimmed associate", " A1", t0, nil, shared.ErrInvalidAssociateId},
		{"zero time", "A1", time.Time{}, nil, profile.ErrInvalidInstant},
		{"bad site", "A1", t0, func(c *profile.Contract) { c.HomeSite = "" }, shared.ErrInvalidSiteCode},
		{"unknown employment", "A1", t0, func(c *profile.Contract) { c.Employment = "CONTRACTOR" }, profile.ErrInvalidEmploymentType},
		{"empty employment", "A1", t0, func(c *profile.Contract) { c.Employment = "" }, profile.ErrInvalidEmploymentType},
		{"lower-case employment", "A1", t0, func(c *profile.Contract) { c.Employment = "employee" }, profile.ErrInvalidEmploymentType},
		{"negative minutes", "A1", t0, func(c *profile.Contract) { c.WeeklyMinutes = -1 }, profile.ErrInvalidContractedMinutes},
		{"4201 minutes", "A1", t0, func(c *profile.Contract) { c.WeeklyMinutes = 4201 }, profile.ErrInvalidContractedMinutes},
		{"employee with an end date", "A1", t0, func(c *profile.Contract) { c.EngagementEndsOn = day(t, "2027-01-01") }, profile.ErrEngagementEndForbidden},
		{"employee with an impossible end date", "A1", t0, func(c *profile.Contract) { c.EngagementEndsOn = shared.LocalDate{Year: 2027, Month: 2, Day: 30} }, profile.ErrEngagementEndForbidden},
		{"agency without an end date", "A1", t0, func(c *profile.Contract) { *c = agency(t); c.EngagementEndsOn = shared.LocalDate{} }, profile.ErrEngagementEndRequired},
		{"agency with an impossible end date", "A1", t0, func(c *profile.Contract) {
			*c = agency(t)
			c.EngagementEndsOn = shared.LocalDate{Year: 2027, Month: 2, Day: 30}
		}, shared.ErrInvalidLocalDate},
	}
	for _, c := range cases {
		contract := employee()
		if c.mutate != nil {
			c.mutate(&contract)
		}
		p, err := profile.Register(c.now, c.id, contract)
		if !errors.Is(err, c.want) || p != nil {
			t.Errorf("%s: Register = %v, %v; want %v", c.name, p, err, c.want)
		}
	}
}

func TestRegisterAcceptsTheMinutesBoundaries(t *testing.T) {
	for _, minutes := range []int{0, 1, 4199, 4200} {
		c := employee()
		c.WeeklyMinutes = minutes
		if _, err := profile.Register(t0, "A1", c); err != nil {
			t.Errorf("%d minutes: %v", minutes, err)
		}
	}
}

func TestChangeContractReplacesTheFourFieldsWithoutAnEvent(t *testing.T) {
	p := registered(t)
	later := t0.Add(48 * time.Hour)
	if err := p.ChangeContract(later, agency(t)); err != nil {
		t.Fatal(err)
	}
	if p.Employment() != profile.Agency || p.EngagementEndsOn().String() != "2027-03-31" || p.ContractedWeeklyMinutes() != 0 || p.HomeSite() != "WH1" {
		t.Errorf("contract = %+v", p.Contract())
	}
	if p.Version() != 2 || !p.UpdatedAt().Equal(later) || !p.RegisteredAt().Equal(t0) {
		t.Errorf("v%d updated %v registered %v", p.Version(), p.UpdatedAt(), p.RegisteredAt())
	}
	if p.PullEvents() != nil {
		t.Error("a contract change raises no event")
	}
	back := employee()
	back.HomeSite = "WH2"
	if err := p.ChangeContract(later, back); err != nil || p.Version() != 3 || !p.EngagementEndsOn().IsZero() || p.HomeSite() != "WH2" {
		t.Errorf("back to employee at WH2: %v v%d %+v", err, p.Version(), p.Contract())
	}
}

func TestChangeContractChangesEachFieldAlone(t *testing.T) {
	base := agency(t)
	changes := map[string]func(*profile.Contract){
		"site":    func(c *profile.Contract) { c.HomeSite = "WH9" },
		"minutes": func(c *profile.Contract) { c.WeeklyMinutes = 4200 },
		"end":     func(c *profile.Contract) { c.EngagementEndsOn = day(t, "2027-04-01") },
	}
	for label, change := range changes {
		p, _ := profile.Register(t0, "A1", base)
		next := base
		change(&next)
		if err := p.ChangeContract(t0, next); err != nil || p.Version() != 2 || p.Contract() != next {
			t.Errorf("%s: %v v%d %+v", label, err, p.Version(), p.Contract())
		}
	}
	e, _ := profile.Register(t0, "A1", employee())
	toAgency := employee()
	toAgency.Employment, toAgency.EngagementEndsOn = profile.Agency, day(t, "2027-03-31")
	if err := e.ChangeContract(t0, toAgency); err != nil || e.Employment() != profile.Agency {
		t.Errorf("employment alone: %v", err)
	}
}

func TestChangeContractRefusalsLeaveTheProfileAlone(t *testing.T) {
	cases := []struct {
		name string
		now  time.Time
		c    profile.Contract
		want error
	}{
		{"same contract", t0, employee(), profile.ErrNoChange},
		{"same contract later", t0.Add(time.Hour), employee(), profile.ErrNoChange},
		{"zero time", time.Time{}, agency(t), profile.ErrInvalidInstant},
		{"bad site", t0, profile.Contract{HomeSite: " ", Employment: profile.Employee}, shared.ErrInvalidSiteCode},
		{"bad employment", t0, profile.Contract{HomeSite: "WH1", Employment: "X"}, profile.ErrInvalidEmploymentType},
		{"4201 minutes", t0, profile.Contract{HomeSite: "WH1", Employment: profile.Employee, WeeklyMinutes: 4201}, profile.ErrInvalidContractedMinutes},
		{"agency without end", t0, profile.Contract{HomeSite: "WH1", Employment: profile.Agency}, profile.ErrEngagementEndRequired},
		{"employee with end", t0, profile.Contract{HomeSite: "WH1", Employment: profile.Employee, EngagementEndsOn: day(t, "2027-01-01")}, profile.ErrEngagementEndForbidden},
	}
	for _, c := range cases {
		p := registered(t)
		before := p.Snapshot()
		if err := p.ChangeContract(c.now, c.c); !errors.Is(err, c.want) {
			t.Errorf("%s: error = %v, want %v", c.name, err, c.want)
		}
		if !reflect.DeepEqual(p.Snapshot(), before) || p.PullEvents() != nil {
			t.Errorf("%s: a refused command changed the profile", c.name)
		}
	}
}

func TestChangeContractKeepsTheQualifications(t *testing.T) {
	p := registered(t)
	grant(t, p, qual(t, "Forklift", "2026-01-01", ""))
	if err := p.ChangeContract(t0, agency(t)); err != nil {
		t.Fatal(err)
	}
	if len(p.Qualifications()) != 1 || p.Version() != 3 {
		t.Errorf("qualifications %v, version %d", p.Qualifications(), p.Version())
	}
}

func TestEmploymentTypeValid(t *testing.T) {
	if !profile.Employee.Valid() || !profile.Agency.Valid() || profile.EmploymentType("").Valid() || profile.EmploymentType("employee").Valid() {
		t.Error("only EMPLOYEE and AGENCY are valid")
	}
	if profile.Employee != "EMPLOYEE" || profile.Agency != "AGENCY" {
		t.Error("the wire values are EMPLOYEE and AGENCY")
	}
}

func TestSentinelMessages(t *testing.T) {
	for err, want := range map[error]string{
		profile.ErrInvalidEmploymentType:      "employment type must be EMPLOYEE or AGENCY",
		profile.ErrInvalidContractedMinutes:   "contracted weekly minutes must be 0..4200",
		profile.ErrEngagementEndRequired:      "an agency profile needs an engagement end date",
		profile.ErrEngagementEndForbidden:     "an employee profile has no engagement end date",
		profile.ErrInvalidQualificationWindow: "a qualification cannot be valid until a day before it is valid from",
		profile.ErrQualificationExpired:       "the qualification has already expired",
		profile.ErrTooManyQualifications:      "a profile holds at most 64 qualifications",
		profile.ErrQualificationNotHeld:       "the qualification is not held",
		profile.ErrInvalidInstant:             "the time of a command must not be the zero time",
		profile.ErrNoChange:                   "the profile already has that state",
		profile.ErrInvalidSnapshot:            "invalid snapshot",
		profile.ErrProfileExists:              "a work profile for that associate already exists",
		profile.ErrConcurrentUpdate:           "the record was changed by another request",
	} {
		if err.Error() != want {
			t.Errorf("%q, want %q", err, want)
		}
	}
	if errors.Is(profile.ErrProfileExists, profile.ErrConcurrentUpdate) || errors.Is(profile.ErrConcurrentUpdate, profile.ErrProfileExists) {
		t.Error("the two repository sentinels must be distinct")
	}
}

// The calendar and the profile return one value, so the HTTP error table and the replay class that
// map the calendar's cover the profile's with no row of their own.
func TestErrConcurrentUpdateIsOneSentinel(t *testing.T) {
	if profile.ErrConcurrentUpdate != calendar.ErrConcurrentUpdate || profile.ErrConcurrentUpdate != shared.ErrConcurrentUpdate {
		t.Fatal("profile, calendar and shared must hold the same ErrConcurrentUpdate value")
	}
	if !errors.Is(profile.ErrConcurrentUpdate, calendar.ErrConcurrentUpdate) || !errors.Is(fmt.Errorf("save: %w", calendar.ErrConcurrentUpdate), profile.ErrConcurrentUpdate) {
		t.Fatal("errors.Is must see through a wrap in both directions")
	}
}

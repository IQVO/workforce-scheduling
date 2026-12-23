package usecases_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestRegisterProfileStoresItAndAnswersTheView(t *testing.T) {
	e := newProfileEnv(t)
	got := e.register(agencyCmd("AG-7"))
	want := views.WorkProfileView{
		AssociateId: "AG-7", HomeSite: "WH2", Employment: "AGENCY", ContractedWeeklyMinutes: 0, EngagementEndsOn: "2027-03-31",
		Qualifications: []views.QualificationView{}, Version: 1, RegisteredAt: "2026-12-20T12:00:00Z", UpdatedAt: "2026-12-20T12:00:00Z",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("view = %+v, want %+v", got, want)
	}
	stored, err := e.svc.GetProfile(context.Background(), "AG-7")
	if err != nil || !reflect.DeepEqual(stored, want) {
		t.Fatalf("stored view = %+v, %v", stored, err)
	}
	if e.clock.reads != 1 || len(e.store.Appended()) != 0 {
		t.Fatalf("clock reads %d, events %v: one read and no event", e.clock.reads, e.store.EventNames())
	}
}

func TestRegisterProfileTwiceIsRefusedAndKeepsTheFirst(t *testing.T) {
	e := newProfileEnv(t)
	e.register(employeeCmd("A100"))
	before := e.fingerprint()
	other := agencyCmd("A100")
	_, err := e.svc.RegisterProfile(context.Background(), other)
	if !errors.Is(err, profile.ErrProfileExists) || err.Error() != "a work profile for that associate already exists: A100" {
		t.Fatalf("error = %v", err)
	}
	if e.fingerprint() != before {
		t.Fatal("the refused registration changed the store")
	}
}

func TestRegisterProfileRefusesWhatTheInputsGetWrongBeforeAnyUnitOfWork(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*usecases.RegisterProfileCmd)
		want error
	}{
		{"blank associate", func(c *usecases.RegisterProfileCmd) { c.AssociateId = "  " }, shared.ErrInvalidAssociateId},
		{"blank site", func(c *usecases.RegisterProfileCmd) { c.HomeSite = "" }, shared.ErrInvalidSiteCode},
		{"unknown employment", func(c *usecases.RegisterProfileCmd) { c.Employment = "CONTRACTOR" }, profile.ErrInvalidEmploymentType},
		{"lower-case employment", func(c *usecases.RegisterProfileCmd) { c.Employment = "employee" }, profile.ErrInvalidEmploymentType},
		{"4201 minutes", func(c *usecases.RegisterProfileCmd) { c.ContractedWeeklyMinutes = 4201 }, profile.ErrInvalidContractedMinutes},
		{"negative minutes", func(c *usecases.RegisterProfileCmd) { c.ContractedWeeklyMinutes = -1 }, profile.ErrInvalidContractedMinutes},
		{"employee with an end date", func(c *usecases.RegisterProfileCmd) { c.EngagementEndsOn = "2027-01-01" }, profile.ErrEngagementEndForbidden},
		{"agency without an end date", func(c *usecases.RegisterProfileCmd) { c.Employment = "AGENCY" }, profile.ErrEngagementEndRequired},
		{"bad end date", func(c *usecases.RegisterProfileCmd) { c.Employment, c.EngagementEndsOn = "AGENCY", "2027-02-30" }, shared.ErrInvalidLocalDate},
	}
	for _, c := range cases {
		e := newProfileEnv(t)
		cmd := employeeCmd("A100")
		c.mut(&cmd)
		if _, err := e.svc.RegisterProfile(context.Background(), cmd); !errors.Is(err, c.want) {
			t.Errorf("%s: error = %v, want %v", c.name, err, c.want)
		}
		if e.fingerprint() != "[]" {
			t.Errorf("%s: the store changed: %s", c.name, e.fingerprint())
		}
	}
}

func TestRegisterProfileTrimsTheAssociateAndTheSite(t *testing.T) {
	e := newProfileEnv(t)
	cmd := employeeCmd(" A100 ")
	cmd.HomeSite = " WH1 "
	v := e.register(cmd)
	if v.AssociateId != "A100" || v.HomeSite != "WH1" {
		t.Fatalf("view = %+v", v)
	}
}

func TestChangeProfileContractReplacesTheFourFields(t *testing.T) {
	e := newProfileEnv(t)
	e.register(employeeCmd("A100"))
	e.clock.Advance(time.Hour)
	v, err := e.svc.ChangeProfileContract(context.Background(), usecases.ChangeProfileContractCmd{
		AssociateId: "A100", ProfileContractSpec: agencyCmd("x").ProfileContractSpec,
	})
	must(t, err)
	if v.HomeSite != "WH2" || v.Employment != "AGENCY" || v.EngagementEndsOn != "2027-03-31" || v.ContractedWeeklyMinutes != 0 || v.Version != 2 {
		t.Fatalf("view = %+v", v)
	}
	if v.RegisteredAt != "2026-12-20T12:00:00Z" || v.UpdatedAt != "2026-12-20T13:00:00Z" || len(e.store.Appended()) != 0 {
		t.Fatalf("registered %s updated %s events %v", v.RegisteredAt, v.UpdatedAt, e.store.EventNames())
	}
	if e.clock.reads != 2 {
		t.Fatalf("clock reads = %d, want one per command", e.clock.reads)
	}
}

func TestChangeProfileContractRefusals(t *testing.T) {
	same := employeeCmd("A100").ProfileContractSpec
	bad := func(mut func(*usecases.ProfileContractSpec)) usecases.ChangeProfileContractCmd {
		spec := same
		mut(&spec)
		return usecases.ChangeProfileContractCmd{AssociateId: "A100", ProfileContractSpec: spec}
	}
	run := func(cmd usecases.ChangeProfileContractCmd) func(*penv) error {
		return func(e *penv) error { _, err := e.svc.ChangeProfileContract(context.Background(), cmd); return err }
	}
	runProfileRefusals(t, []profileRefusal{
		{"no change", run(usecases.ChangeProfileContractCmd{AssociateId: "A100", ProfileContractSpec: same}), profile.ErrNoChange},
		{"unknown associate", run(usecases.ChangeProfileContractCmd{AssociateId: "ZZ", ProfileContractSpec: same}), ports.ErrNotFound},
		{"blank associate", run(usecases.ChangeProfileContractCmd{AssociateId: "", ProfileContractSpec: same}), shared.ErrInvalidAssociateId},
		{"bad site", run(bad(func(s *usecases.ProfileContractSpec) { s.HomeSite = "" })), shared.ErrInvalidSiteCode},
		{"bad minutes", run(bad(func(s *usecases.ProfileContractSpec) { s.ContractedWeeklyMinutes = 5000 })), profile.ErrInvalidContractedMinutes},
		{"bad end date", run(bad(func(s *usecases.ProfileContractSpec) { s.EngagementEndsOn = "soon" })), shared.ErrInvalidLocalDate},
		{"agency without an end", run(bad(func(s *usecases.ProfileContractSpec) { s.Employment = "AGENCY" })), profile.ErrEngagementEndRequired},
	})
}

func TestGrantQualificationAppendsTheEventWithTheVersion(t *testing.T) {
	e := newProfileEnv(t)
	e.register(employeeCmd("A100"))
	v := e.grant("A100", "Forklift", "2026-12-01", "2027-06-30")
	wantQ := []views.QualificationView{{Name: "Forklift", ValidFrom: "2026-12-01", ValidUntil: "2027-06-30"}}
	if !reflect.DeepEqual(v.Qualifications, wantQ) || v.Version != 2 {
		t.Fatalf("view = %+v", v)
	}
	want := profile.QualificationGranted{
		AssociateId: "A100", Qualification: "Forklift", ValidFrom: shared.LocalDate{Year: 2026, Month: 12, Day: 1},
		ValidUntil: shared.LocalDate{Year: 2027, Month: 6, Day: 30}, Version: 2, OccurredAt: t0,
	}
	if got := e.grantedEvent(0); got != want || !reflect.DeepEqual(e.store.EventNames(), []string{"QualificationGranted"}) {
		t.Fatalf("event = %+v, want %+v", got, want)
	}
}

func TestGrantQualificationWithoutAnEndAndTheRenewal(t *testing.T) {
	e := newProfileEnv(t)
	e.register(employeeCmd("A100"))
	v := e.grant("A100", "Forklift", "2026-12-01", "")
	if v.Qualifications[0].ValidUntil != "" || !e.grantedEvent(0).ValidUntil.IsZero() {
		t.Fatalf("an open window: %+v", v.Qualifications)
	}
	v = e.grant("A100", "Forklift", "2026-12-01", "2027-12-31")
	if v.Version != 3 || len(v.Qualifications) != 1 || v.Qualifications[0].ValidUntil != "2027-12-31" {
		t.Fatalf("renewed view = %+v", v)
	}
	if got := e.grantedEvent(1); got.Version != 3 || got.ValidUntil.String() != "2027-12-31" {
		t.Fatalf("renewal event = %+v", got)
	}
}

// "Today" is the UTC day of the clock: at 22:00 UTC on the 20th a clock reading the 21st at +03:00
// still judges a qualification ending on the 20th as live, and one ending on the 19th as expired.
func TestGrantQualificationJudgesExpiryByTheUTCDayOfTheClock(t *testing.T) {
	for _, c := range []struct {
		now, until string
		want       error
	}{
		{"2026-12-21T01:00:00+03:00", "2026-12-20", nil},
		{"2026-12-21T01:00:00+03:00", "2026-12-19", profile.ErrQualificationExpired},
		{"2026-12-20T23:59:59Z", "2026-12-20", nil},
		{"2026-12-21T00:00:00Z", "2026-12-20", profile.ErrQualificationExpired},
		{"2026-12-20T20:00:00-05:00", "2026-12-20", profile.ErrQualificationExpired},
	} {
		e := newProfileEnv(t)
		e.register(employeeCmd("A100"))
		at, err := time.Parse(time.RFC3339, c.now)
		must(t, err)
		e.clock.Set(at)
		_, err = e.svc.GrantQualification(context.Background(), usecases.GrantQualificationCmd{AssociateId: "A100", Qualification: "F", ValidFrom: "2026-12-01", ValidUntil: c.until})
		if !errors.Is(err, c.want) && (err != nil || c.want != nil) {
			t.Errorf("now %s until %s: error = %v, want %v", c.now, c.until, err, c.want)
		}
	}
}

func TestGrantQualificationRefusals(t *testing.T) {
	grant := func(id, name, from, until string) func(*penv) error {
		return func(e *penv) error {
			_, err := e.svc.GrantQualification(context.Background(), usecases.GrantQualificationCmd{AssociateId: id, Qualification: name, ValidFrom: from, ValidUntil: until})
			return err
		}
	}
	runProfileRefusals(t, []profileRefusal{
		{"same window", grant("A100", "Forklift", "2026-12-01", ""), profile.ErrNoChange},
		{"unknown associate", grant("ZZ", "Forklift", "2026-12-01", ""), ports.ErrNotFound},
		{"blank associate", grant("", "Forklift", "2026-12-01", ""), shared.ErrInvalidAssociateId},
		{"blank name", grant("A100", " ", "2026-12-01", ""), shared.ErrInvalidQualificationName},
		{"no start", grant("A100", "Reach", "", ""), shared.ErrInvalidLocalDate},
		{"bad start", grant("A100", "Reach", "2026-13-01", ""), shared.ErrInvalidLocalDate},
		{"bad end", grant("A100", "Reach", "2026-12-01", "x"), shared.ErrInvalidLocalDate},
		{"ends before it starts", grant("A100", "Reach", "2026-12-25", "2026-12-24"), profile.ErrInvalidQualificationWindow},
		{"expired", grant("A100", "Reach", "2026-01-01", "2026-12-19"), profile.ErrQualificationExpired},
	})
}

func TestGrantQualificationRefusesThe65thName(t *testing.T) {
	e := newProfileEnv(t)
	e.register(employeeCmd("A100"))
	for i := range profile.MaxQualifications {
		e.grant("A100", "Q"+string(rune('A'+i/26))+string(rune('a'+i%26)), "2026-12-01", "")
	}
	before := e.fingerprint()
	_, err := e.svc.GrantQualification(context.Background(), usecases.GrantQualificationCmd{AssociateId: "A100", Qualification: "One-too-many", ValidFrom: "2026-12-01"})
	if !errors.Is(err, profile.ErrTooManyQualifications) || e.fingerprint() != before {
		t.Fatalf("65th: %v", err)
	}
}

func TestRevokeQualification(t *testing.T) {
	e := newProfileEnv(t)
	e.register(employeeCmd("A100"))
	e.grant("A100", "Forklift", "2026-12-01", "")
	e.grant("A100", "Reach", "2026-12-01", "")
	e.clock.Advance(time.Hour)
	v, err := e.svc.RevokeQualification(context.Background(), "A100", "Forklift")
	must(t, err)
	if v.Version != 4 || len(v.Qualifications) != 1 || v.Qualifications[0].Name != "Reach" || v.UpdatedAt != "2026-12-20T13:00:00Z" {
		t.Fatalf("view = %+v", v)
	}
	events := e.store.Appended()
	want := profile.QualificationRevoked{AssociateId: "A100", Qualification: "Forklift", Version: 4, OccurredAt: t0.Add(time.Hour)}
	if len(events) != 3 || events[2] != want {
		t.Fatalf("events = %+v", events)
	}
}

func TestRevokeQualificationRefusals(t *testing.T) {
	revoke := func(id, name string) func(*penv) error {
		return func(e *penv) error { _, err := e.svc.RevokeQualification(context.Background(), id, name); return err }
	}
	runProfileRefusals(t, []profileRefusal{
		{"not held", revoke("A100", "Reach"), profile.ErrQualificationNotHeld},
		{"another case", revoke("A100", "forklift"), profile.ErrQualificationNotHeld},
		{"unknown associate", revoke("ZZ", "Forklift"), ports.ErrNotFound},
		{"blank associate", revoke("", "Forklift"), shared.ErrInvalidAssociateId},
		{"blank name", revoke("A100", ""), shared.ErrInvalidQualificationName},
	})
}

func TestNotFoundNamesTheAssociate(t *testing.T) {
	e := newProfileEnv(t)
	_, err := e.svc.GetProfile(context.Background(), "ZZ")
	if !errors.Is(err, ports.ErrNotFound) || err.Error() != "work profile ZZ: ports: not found" {
		t.Fatalf("error = %v", err)
	}
	_, err = e.svc.RevokeQualification(context.Background(), "ZZ", "F")
	if err == nil || err.Error() != "work profile ZZ: ports: not found" {
		t.Fatalf("error = %v", err)
	}
}

// Every effective command bumps the version by one and raises its events in order, each carrying
// the version its command produced.
func TestEventsFollowTheCommandsInOrderWithTheirVersions(t *testing.T) {
	e := newProfileEnv(t)
	e.register(employeeCmd("A100"))
	e.grant("A100", "Forklift", "2026-12-01", "")
	e.grant("A100", "Reach", "2026-12-01", "")
	_, err := e.svc.ChangeProfileContract(context.Background(), usecases.ChangeProfileContractCmd{AssociateId: "A100", ProfileContractSpec: agencyCmd("x").ProfileContractSpec})
	must(t, err)
	_, err = e.svc.RevokeQualification(context.Background(), "A100", "Forklift")
	must(t, err)
	e.grant("A100", "Reach", "2026-12-02", "")
	if got := e.store.EventNames(); !reflect.DeepEqual(got, []string{"QualificationGranted", "QualificationGranted", "QualificationRevoked", "QualificationGranted"}) {
		t.Fatalf("events = %v", got)
	}
	var versions []shared.Version
	for _, ev := range e.store.Appended() {
		switch v := ev.(type) {
		case profile.QualificationGranted:
			versions = append(versions, v.Version)
		case profile.QualificationRevoked:
			versions = append(versions, v.Version)
		}
	}
	if !reflect.DeepEqual(versions, []shared.Version{2, 3, 5, 6}) {
		t.Fatalf("versions = %v", versions)
	}
}

// Every command trims the associate id and the qualification name the way the registration does.
func TestCommandsTrimTheirIdentifiers(t *testing.T) {
	e := newProfileEnv(t)
	e.register(employeeCmd("A100"))
	v := e.grant(" A100 ", " Forklift\t", "2026-12-01", "")
	if v.AssociateId != "A100" || v.Qualifications[0].Name != "Forklift" {
		t.Fatalf("grant view = %+v", v)
	}
	spec := agencyCmd("x").ProfileContractSpec
	spec.HomeSite = " WH2 "
	v, err := e.svc.ChangeProfileContract(context.Background(), usecases.ChangeProfileContractCmd{AssociateId: " A100", ProfileContractSpec: spec})
	if err != nil || v.HomeSite != "WH2" {
		t.Fatalf("change view = %+v, %v", v, err)
	}
	if v, err = e.svc.RevokeQualification(context.Background(), "A100 ", " Forklift "); err != nil || len(v.Qualifications) != 0 {
		t.Fatalf("revoke view = %+v, %v", v, err)
	}
	if v, err = e.svc.GetProfile(context.Background(), "\tA100"); err != nil || v.AssociateId != "A100" {
		t.Fatalf("get view = %+v, %v", v, err)
	}
}

package profile_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestGrantAddsAQualificationAndRaisesTheEvent(t *testing.T) {
	p := registered(t)
	now := t0.Add(time.Hour)
	q := qual(t, "Forklift", "2026-12-01", "2027-06-30")
	if err := p.GrantQualification(now, day(t, today), q); err != nil {
		t.Fatal(err)
	}
	if p.Version() != 2 || !p.UpdatedAt().Equal(now) || !reflect.DeepEqual(p.Qualifications(), []profile.Qualification{q}) {
		t.Errorf("state: v%d %v %v", p.Version(), p.UpdatedAt(), p.Qualifications())
	}
	want := profile.QualificationGranted{
		AssociateId: "A100", Qualification: "Forklift", ValidFrom: day(t, "2026-12-01"), ValidUntil: day(t, "2027-06-30"),
		Version: 2, OccurredAt: now,
	}
	events := p.PullEvents()
	if len(events) != 1 || !reflect.DeepEqual(events[0], want) || events[0].EventName() != "QualificationGranted" {
		t.Errorf("events = %+v, want %+v", events, want)
	}
	if p.PullEvents() != nil {
		t.Error("events are pulled once")
	}
}

func TestGrantWithoutAnEndDoesNotExpire(t *testing.T) {
	p := registered(t)
	grant(t, p, qual(t, "Forklift", "2026-12-01", ""))
	ev := p.PullEvents()[0].(profile.QualificationGranted)
	if !ev.ValidUntil.IsZero() || !p.Holds("Forklift", day(t, "2100-12-31")) {
		t.Errorf("an open window never ends: %+v", ev)
	}
}

func TestGrantRenewsWithAnotherWindow(t *testing.T) {
	p := registered(t)
	grant(t, p, qual(t, "Forklift", "2026-12-01", "2026-12-31"))
	p.PullEvents()
	renewed := qual(t, "Forklift", "2026-12-01", "2027-12-31")
	if err := p.GrantQualification(t0.Add(time.Hour), day(t, today), renewed); err != nil {
		t.Fatal(err)
	}
	if got := p.Qualifications(); !reflect.DeepEqual(got, []profile.Qualification{renewed}) || p.Version() != 3 {
		t.Errorf("renewal: %v v%d", got, p.Version())
	}
	events := p.PullEvents()
	if len(events) != 1 || events[0].(profile.QualificationGranted).Version != 3 || events[0].(profile.QualificationGranted).ValidUntil.String() != "2027-12-31" {
		t.Errorf("events = %+v", events)
	}
	for _, other := range []profile.Qualification{qual(t, "Forklift", "2026-12-02", "2027-12-31"), qual(t, "Forklift", "2026-12-01", "")} {
		if err := p.GrantQualification(t0, day(t, today), other); err != nil {
			t.Errorf("renewal with %+v: %v", other, err)
		}
	}
}

func TestGrantTheSameWindowIsNoChange(t *testing.T) {
	p := registered(t)
	q := qual(t, "Forklift", "2026-12-01", "2027-06-30")
	grant(t, p, q)
	p.PullEvents()
	if err := p.GrantQualification(t0.Add(time.Hour), day(t, today), q); !errors.Is(err, profile.ErrNoChange) {
		t.Fatalf("same window: %v", err)
	}
	if p.Version() != 2 || !p.UpdatedAt().Equal(t0) || p.PullEvents() != nil {
		t.Errorf("a no-op changed the profile: v%d %v", p.Version(), p.UpdatedAt())
	}
}

func TestGrantRefusals(t *testing.T) {
	cases := []struct {
		name  string
		now   time.Time
		today string
		q     profile.Qualification
		want  error
	}{
		{"zero time", time.Time{}, today, qual(t, "F", "2026-12-01", ""), profile.ErrInvalidInstant},
		{"blank name", t0, today, profile.Qualification{Name: "", ValidFrom: day(t, "2026-12-01")}, shared.ErrInvalidQualificationName},
		{"untrimmed name", t0, today, profile.Qualification{Name: " F", ValidFrom: day(t, "2026-12-01")}, shared.ErrInvalidQualificationName},
		{"no start day", t0, today, profile.Qualification{Name: "F"}, shared.ErrInvalidLocalDate},
		{"impossible start day", t0, today, profile.Qualification{Name: "F", ValidFrom: shared.LocalDate{Year: 2026, Month: 2, Day: 30}}, shared.ErrInvalidLocalDate},
		{"impossible end day", t0, today, profile.Qualification{Name: "F", ValidFrom: day(t, "2026-12-01"), ValidUntil: shared.LocalDate{Year: 2026, Month: 2, Day: 30}}, shared.ErrInvalidLocalDate},
		{"ends before it starts", t0, today, qual(t, "F", "2027-01-02", "2027-01-01"), profile.ErrInvalidQualificationWindow},
		{"expired yesterday", t0, today, qual(t, "F", "2026-01-01", "2026-12-20"), profile.ErrQualificationExpired},
		{"expired long ago", t0, today, qual(t, "F", "2020-01-01", "2020-01-02"), profile.ErrQualificationExpired},
		{"impossible today", t0, "", qual(t, "F", "2026-12-01", ""), shared.ErrInvalidLocalDate},
	}
	for _, c := range cases {
		p := registered(t)
		before := p.Snapshot()
		var todayDate shared.LocalDate
		if c.today != "" {
			todayDate = day(t, c.today)
		}
		if err := p.GrantQualification(c.now, todayDate, c.q); !errors.Is(err, c.want) {
			t.Errorf("%s: error = %v, want %v", c.name, err, c.want)
		}
		if !reflect.DeepEqual(p.Snapshot(), before) || p.PullEvents() != nil {
			t.Errorf("%s: a refused command changed the profile", c.name)
		}
	}
}

// A grant that ends today, or on its own start day, is valid: expiry is strictly before today.
func TestGrantWindowBoundaries(t *testing.T) {
	for label, q := range map[string]profile.Qualification{
		"ends today":           qual(t, "A", "2026-01-01", today),
		"one day, today":       qual(t, "B", today, today),
		"one day, in the past": qual(t, "C", "2026-12-01", "2026-12-21"),
		"starts in the future": qual(t, "D", "2027-01-01", "2027-01-01"),
		"starts after today":   qual(t, "E", "2027-06-01", ""),
	} {
		p := registered(t)
		if err := p.GrantQualification(t0, day(t, today), q); err != nil {
			t.Errorf("%s: %v", label, err)
		}
	}
}

func TestGrantTheSixtyFifthDistinctNameIsRefused(t *testing.T) {
	p := withQualifications(t, 63)
	grant(t, p, qual(t, "Q63", "2026-01-01", ""))
	before := p.Snapshot()
	err := p.GrantQualification(t0, day(t, today), qual(t, "Q64", "2026-01-01", ""))
	if !errors.Is(err, profile.ErrTooManyQualifications) {
		t.Fatalf("the 65th: %v", err)
	}
	if !reflect.DeepEqual(p.Snapshot(), before) {
		t.Error("a refused grant changed the profile")
	}
	// A renewal and a revoke followed by a new name still work at the limit.
	if err := p.GrantQualification(t0, day(t, today), qual(t, "Q10", "2026-02-01", "")); err != nil {
		t.Errorf("renewal at the limit: %v", err)
	}
	if err := p.RevokeQualification(t0, "Q00"); err != nil {
		t.Fatal(err)
	}
	if err := p.GrantQualification(t0, day(t, today), qual(t, "Q64", "2026-01-01", "")); err != nil {
		t.Errorf("a new name after a revoke: %v", err)
	}
	if len(p.Qualifications()) != profile.MaxQualifications {
		t.Errorf("%d qualifications", len(p.Qualifications()))
	}
}

func TestRevokeRemovesAndRaisesTheEvent(t *testing.T) {
	p := registered(t)
	grant(t, p, qual(t, "Forklift", "2026-12-01", ""))
	// Granted on the 5th while still valid, expired by the 21st, and still revocable.
	if err := p.GrantQualification(t0, day(t, "2026-12-05"), qual(t, "Reach", "2026-12-01", "2026-12-10")); err != nil {
		t.Fatal(err)
	}
	p.PullEvents()
	now := t0.Add(2 * time.Hour)
	if err := p.RevokeQualification(now, "Reach"); err != nil {
		t.Fatal(err)
	}
	if p.Version() != 4 || !p.UpdatedAt().Equal(now) || len(p.Qualifications()) != 1 {
		t.Errorf("state: v%d %v %v", p.Version(), p.UpdatedAt(), p.Qualifications())
	}
	want := profile.QualificationRevoked{AssociateId: "A100", Qualification: "Reach", Version: 4, OccurredAt: now}
	events := p.PullEvents()
	if len(events) != 1 || !reflect.DeepEqual(events[0], want) || events[0].EventName() != "QualificationRevoked" {
		t.Errorf("events = %+v, want %+v", events, want)
	}
	if p.Holds("Reach", day(t, "2026-12-05")) {
		t.Error("a revoked qualification is not held")
	}
}

func TestRevokeRefusals(t *testing.T) {
	cases := []struct {
		name string
		now  time.Time
		q    shared.QualificationName
		want error
	}{
		{"zero time", time.Time{}, "Forklift", profile.ErrInvalidInstant},
		{"blank name", t0, "", shared.ErrInvalidQualificationName},
		{"untrimmed name", t0, " Forklift", shared.ErrInvalidQualificationName},
		{"not held", t0, "Reach", profile.ErrQualificationNotHeld},
		{"another case", t0, "forklift", profile.ErrQualificationNotHeld},
	}
	for _, c := range cases {
		p := registered(t)
		grant(t, p, qual(t, "Forklift", "2026-12-01", ""))
		p.PullEvents()
		before := p.Snapshot()
		if err := p.RevokeQualification(c.now, c.q); !errors.Is(err, c.want) {
			t.Errorf("%s: error = %v, want %v", c.name, err, c.want)
		}
		if !reflect.DeepEqual(p.Snapshot(), before) || p.PullEvents() != nil {
			t.Errorf("%s: a refused command changed the profile", c.name)
		}
	}
}

// Holds is true from the first to the last day of the window, both inclusive.
func TestHoldsBoundaries(t *testing.T) {
	p := registered(t)
	grant(t, p, qual(t, "Forklift", "2026-12-24", "2026-12-26"))
	grant(t, p, qual(t, "Reach", "2026-12-24", ""))
	for _, c := range []struct {
		on       string
		forklift bool
		reach    bool
	}{
		{"2026-12-23", false, false}, {"2026-12-24", true, true}, {"2026-12-25", true, true},
		{"2026-12-26", true, true}, {"2026-12-27", false, true}, {"2100-12-31", false, true},
	} {
		if got := p.Holds("Forklift", day(t, c.on)); got != c.forklift {
			t.Errorf("Holds(Forklift, %s) = %v", c.on, got)
		}
		if got := p.Holds("Reach", day(t, c.on)); got != c.reach {
			t.Errorf("Holds(Reach, %s) = %v", c.on, got)
		}
	}
	if p.Holds("forklift", day(t, "2026-12-25")) || p.Holds("Other", day(t, "2026-12-25")) || p.Holds("Forklift", shared.LocalDate{}) {
		t.Error("names compare exactly and a zero day is held by nothing")
	}
}

func TestQualifiedOnListsTheNamesHeldSorted(t *testing.T) {
	p := registered(t)
	grant(t, p, qual(t, "reach", "2026-12-01", ""))
	grant(t, p, qual(t, "Reach", "2026-12-01", "2026-12-24"))
	grant(t, p, qual(t, "Forklift", "2026-12-25", ""))
	grant(t, p, qual(t, "Zebra", "2026-12-01", "2026-12-25"))
	for on, want := range map[string][]shared.QualificationName{
		"2026-11-30": {},
		"2026-12-24": {"Reach", "Zebra", "reach"},
		"2026-12-25": {"Forklift", "Zebra", "reach"},
		"2026-12-26": {"Forklift", "reach"},
	} {
		if got := p.QualifiedOn(day(t, on)); !reflect.DeepEqual(got, want) {
			t.Errorf("QualifiedOn(%s) = %v, want %v", on, got, want)
		}
	}
}

func TestQualificationsAreSortedAndIndependentOfTheProfile(t *testing.T) {
	p := registered(t)
	for _, n := range []string{"b", "a", "C", "B"} {
		grant(t, p, qual(t, n, "2026-12-01", ""))
	}
	got := p.Qualifications()
	names := make([]string, 0, len(got))
	for _, q := range got {
		names = append(names, q.Name.String())
	}
	if !reflect.DeepEqual(names, []string{"B", "C", "a", "b"}) {
		t.Errorf("order = %v", names)
	}
	got[0].Name = "changed"
	if p.Qualifications()[0].Name != "B" {
		t.Error("Qualifications returns a copy")
	}
}

func TestEveryCommandRefusesTheZeroTimeBeforeAnythingElse(t *testing.T) {
	p := registered(t)
	grant(t, p, qual(t, "Forklift", "2026-12-01", ""))
	zero := time.Time{}
	for label, err := range map[string]error{
		"change": p.ChangeContract(zero, employee()),
		"grant":  p.GrantQualification(zero, day(t, today), qual(t, "Forklift", "2026-12-01", "")),
		"revoke": p.RevokeQualification(zero, "Nothing"),
	} {
		if !errors.Is(err, profile.ErrInvalidInstant) {
			t.Errorf("%s: %v", label, err)
		}
	}
}

func TestQualificationHeldOn(t *testing.T) {
	q := qual(t, "F", "2026-12-24", "2026-12-26")
	for on, want := range map[string]bool{"2026-12-23": false, "2026-12-24": true, "2026-12-26": true, "2026-12-27": false} {
		if got := q.HeldOn(day(t, on)); got != want {
			t.Errorf("HeldOn(%s) = %v", on, got)
		}
	}
}

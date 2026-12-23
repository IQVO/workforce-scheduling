package profile_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestSnapshotRoundTrip(t *testing.T) {
	plain := registered(t)
	agent, err := profile.Register(t0, assoc(t, "AG1"), agency(t))
	if err != nil {
		t.Fatal(err)
	}
	grant(t, agent, qual(t, "reach", "2026-12-01", "2027-01-31"))
	grant(t, agent, qual(t, "Forklift", "2026-12-01", ""))
	for _, p := range []*profile.WorkProfile{plain, agent, withQualifications(t, profile.MaxQualifications)} {
		snap := p.Snapshot()
		back, err := profile.Restore(snap)
		if err != nil {
			t.Fatalf("Restore: %v", err)
		}
		if !reflect.DeepEqual(back.Snapshot(), snap) {
			t.Errorf("round trip changed the snapshot:\n%+v\n%+v", snap, back.Snapshot())
		}
		if back.PullEvents() != nil {
			t.Error("a restored profile has no pending events")
		}
	}
}

func TestSnapshotFields(t *testing.T) {
	p, err := profile.Register(t0, assoc(t, "AG1"), agency(t))
	if err != nil {
		t.Fatal(err)
	}
	grant(t, p, qual(t, "reach", "2026-12-01", "2027-01-31"))
	grant(t, p, qual(t, "Forklift", "2026-12-01", ""))
	want := profile.Snapshot{
		AssociateId: "AG1", HomeSite: "WH1", Employment: "AGENCY", ContractedWeeklyMinutes: 0, EngagementEndsOn: "2027-03-31",
		Qualifications: []profile.QualificationSnapshot{
			{Name: "Forklift", ValidFrom: "2026-12-01", ValidUntil: ""},
			{Name: "reach", ValidFrom: "2026-12-01", ValidUntil: "2027-01-31"},
		},
		Version: 3, RegisteredAt: t0, UpdatedAt: t0,
	}
	if got := p.Snapshot(); !reflect.DeepEqual(got, want) {
		t.Errorf("snapshot = %+v, want %+v", got, want)
	}
	if got := registered(t).Snapshot(); got.EngagementEndsOn != "" || got.Qualifications == nil || len(got.Qualifications) != 0 {
		t.Errorf("an employee snapshot has no end date and an empty list: %+v", got)
	}
}

func TestRestoreRefusals(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*profile.Snapshot)
		cause  error
	}{
		{"bad associate", func(s *profile.Snapshot) { s.AssociateId = "" }, shared.ErrInvalidAssociateId},
		{"untrimmed associate", func(s *profile.Snapshot) { s.AssociateId = " A1" }, shared.ErrInvalidAssociateId},
		{"bad site", func(s *profile.Snapshot) { s.HomeSite = "" }, shared.ErrInvalidSiteCode},
		{"bad employment", func(s *profile.Snapshot) { s.Employment = "X" }, profile.ErrInvalidEmploymentType},
		{"negative minutes", func(s *profile.Snapshot) { s.ContractedWeeklyMinutes = -1 }, profile.ErrInvalidContractedMinutes},
		{"4201 minutes", func(s *profile.Snapshot) { s.ContractedWeeklyMinutes = 4201 }, profile.ErrInvalidContractedMinutes},
		{"employee with an end date", func(s *profile.Snapshot) { s.EngagementEndsOn = "2027-01-01" }, profile.ErrEngagementEndForbidden},
		{"agency without an end date", func(s *profile.Snapshot) { s.Employment = "AGENCY" }, profile.ErrEngagementEndRequired},
		{"bad end date text", func(s *profile.Snapshot) { s.Employment, s.EngagementEndsOn = "AGENCY", "2027-13-01" }, shared.ErrInvalidLocalDate},
		{"version zero", func(s *profile.Snapshot) { s.Version = 0 }, nil},
		{"negative version", func(s *profile.Snapshot) { s.Version = -3 }, nil},
		{"no registration time", func(s *profile.Snapshot) { s.RegisteredAt = time.Time{} }, nil},
		{"no update time", func(s *profile.Snapshot) { s.UpdatedAt = time.Time{} }, nil},
		{"updated before registered", func(s *profile.Snapshot) { s.UpdatedAt = s.RegisteredAt.Add(-time.Nanosecond) }, nil},
		{"duplicate names", func(s *profile.Snapshot) { s.Qualifications = append(s.Qualifications, s.Qualifications[0]) }, nil},
		{"bad qualification name", func(s *profile.Snapshot) { s.Qualifications[0].Name = " Forklift" }, shared.ErrInvalidQualificationName},
		{"bad start text", func(s *profile.Snapshot) { s.Qualifications[0].ValidFrom = "" }, shared.ErrInvalidLocalDate},
		{"bad end text", func(s *profile.Snapshot) { s.Qualifications[0].ValidUntil = "tomorrow" }, shared.ErrInvalidLocalDate},
		{"inverted window", func(s *profile.Snapshot) { s.Qualifications[0].ValidUntil = "2026-11-30" }, profile.ErrInvalidQualificationWindow},
		{"65 qualifications", func(s *profile.Snapshot) {
			*s = withQualifications(t, 64).Snapshot()
			s.Qualifications = append(s.Qualifications, profile.QualificationSnapshot{Name: "Q64", ValidFrom: "2026-01-01"})
		}, nil},
	}
	for _, c := range cases {
		p := registered(t)
		grant(t, p, qual(t, "Forklift", "2026-12-01", ""))
		snap := p.Snapshot()
		c.mutate(&snap)
		_, err := profile.Restore(snap)
		if !errors.Is(err, profile.ErrInvalidSnapshot) {
			t.Errorf("%s: error = %v, want ErrInvalidSnapshot", c.name, err)
		}
		if c.cause != nil && !errors.Is(err, c.cause) {
			t.Errorf("%s: error = %v, want the cause %v too", c.name, err, c.cause)
		}
	}
}

func TestRestoreAcceptsTheBoundaries(t *testing.T) {
	snap := withQualifications(t, profile.MaxQualifications).Snapshot()
	snap.Version = 1
	snap.ContractedWeeklyMinutes = 4200
	if _, err := profile.Restore(snap); err != nil {
		t.Errorf("64 qualifications, version 1, 4200 minutes: %v", err)
	}
	snap = registered(t).Snapshot()
	snap.ContractedWeeklyMinutes = 0
	if _, err := profile.Restore(snap); err != nil {
		t.Errorf("0 minutes: %v", err)
	}
	snap = registered(t).Snapshot()
	snap.UpdatedAt = snap.RegisteredAt
	if _, err := profile.Restore(snap); err != nil {
		t.Errorf("updated at the instant of registration: %v", err)
	}
	snap = withQualifications(t, 1).Snapshot()
	snap.Qualifications[0].ValidUntil = snap.Qualifications[0].ValidFrom
	if _, err := profile.Restore(snap); err != nil {
		t.Errorf("a one-day window: %v", err)
	}
}

// A snapshot of a profile whose qualifications have all expired is valid: expiry is derived.
func TestRestoreKeepsExpiredQualifications(t *testing.T) {
	p := registered(t)
	if err := p.GrantQualification(t0, day(t, "2026-12-05"), qual(t, "Forklift", "2026-12-01", "2026-12-10")); err != nil {
		t.Fatal(err)
	}
	back, err := profile.Restore(p.Snapshot())
	if err != nil || len(back.Qualifications()) != 1 || back.Holds("Forklift", day(t, today)) {
		t.Errorf("restore: %v %v", err, back.Qualifications())
	}
}

func TestRestoreErrorMessages(t *testing.T) {
	snap := registered(t).Snapshot()
	snap.AssociateId = ""
	_, err := profile.Restore(snap)
	if err == nil || err.Error() != "invalid snapshot: associate id must be 1..64 bytes of valid UTF-8 without control characters" {
		t.Errorf("error = %v", err)
	}
	snap = registered(t).Snapshot()
	snap.Version = 0
	if _, err := profile.Restore(snap); err == nil || err.Error() != "invalid snapshot" {
		t.Errorf("error = %v", err)
	}
}

// Snapshot and Restore each keep their own copy of the qualifications.
func TestSnapshotsShareNothingWithTheProfile(t *testing.T) {
	p := withQualifications(t, 2)
	snap := p.Snapshot()
	snap.Qualifications[0].Name = "changed"
	if p.Qualifications()[0].Name != "Q00" {
		t.Error("Snapshot shares the qualifications")
	}
	snap = p.Snapshot()
	back, err := profile.Restore(snap)
	if err != nil {
		t.Fatal(err)
	}
	snap.Qualifications[0].Name = "changed"
	if back.Qualifications()[0].Name != "Q00" {
		t.Error("Restore keeps the snapshot's slice")
	}
}

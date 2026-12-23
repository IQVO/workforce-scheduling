package profile_test

import (
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// tb is the part of testing.TB that both *testing.T and *rapid.T provide.
type tb interface {
	Helper()
	Fatal(args ...any)
	Fatalf(format string, args ...any)
}

// t0 is the instant of the first command of a test and today the day it falls on.
var t0 = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

const today = "2026-12-21"

func day(t tb, s string) shared.LocalDate {
	t.Helper()
	v, err := shared.ParseLocalDate(s)
	if err != nil {
		t.Fatalf("ParseLocalDate(%q): %v", s, err)
	}
	return v
}

func assoc(t tb, s string) shared.AssociateId {
	t.Helper()
	v, err := shared.NewAssociateId(s)
	if err != nil {
		t.Fatalf("NewAssociateId(%q): %v", s, err)
	}
	return v
}

func name(t tb, s string) shared.QualificationName {
	t.Helper()
	v, err := shared.NewQualificationName(s)
	if err != nil {
		t.Fatalf("NewQualificationName(%q): %v", s, err)
	}
	return v
}

// employee is a full-time employee contract at WH1.
func employee() profile.Contract {
	return profile.Contract{HomeSite: "WH1", Employment: profile.Employee, WeeklyMinutes: 2400}
}

// agency is an agency contract at WH1 that ends on 2027-03-31.
func agency(t tb) profile.Contract {
	return profile.Contract{HomeSite: "WH1", Employment: profile.Agency, WeeklyMinutes: 0, EngagementEndsOn: day(t, "2027-03-31")}
}

func registered(t tb) *profile.WorkProfile {
	t.Helper()
	p, err := profile.Register(t0, assoc(t, "A100"), employee())
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	return p
}

// qual builds a qualification; until "" means it does not expire.
func qual(t tb, n, from, until string) profile.Qualification {
	t.Helper()
	q := profile.Qualification{Name: name(t, n), ValidFrom: day(t, from)}
	if until != "" {
		q.ValidUntil = day(t, until)
	}
	return q
}

func grant(t tb, p *profile.WorkProfile, q profile.Qualification) {
	t.Helper()
	if err := p.GrantQualification(t0, day(t, today), q); err != nil {
		t.Fatalf("GrantQualification(%+v): %v", q, err)
	}
}

// withQualifications grants n distinct qualifications Q00, Q01, ... valid for ever.
func withQualifications(t tb, n int) *profile.WorkProfile {
	t.Helper()
	p := registered(t)
	for i := range n {
		grant(t, p, qual(t, fmt.Sprintf("Q%02d", i), "2026-01-01", ""))
	}
	return p
}

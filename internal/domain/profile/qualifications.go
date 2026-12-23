package profile

import (
	"slices"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// GrantQualification grants q, or renews it when the name is held with another window (the new
// window replaces the old one). today is the day of the grant and must be a real day: a qualification that has expired
// before it is ErrQualificationExpired, a name held with the same window is ErrNoChange, and a 65th
// distinct name is ErrTooManyQualifications. Either way QualificationGranted is raised with the
// version the command produced.
func (p *WorkProfile) GrantQualification(now time.Time, today shared.LocalDate, q Qualification) error {
	if now.IsZero() {
		return ErrInvalidInstant
	}
	if err := q.validate(); err != nil {
		return err
	}
	if !today.Valid() {
		return shared.ErrInvalidLocalDate
	}
	if !q.ValidUntil.IsZero() && q.ValidUntil.Before(today) {
		return ErrQualificationExpired
	}
	held, ok := p.qualifications[q.Name]
	if ok && held == q {
		return ErrNoChange
	}
	if !ok && len(p.qualifications) >= MaxQualifications {
		return ErrTooManyQualifications
	}
	p.qualifications[q.Name] = q
	p.bump(now)
	p.events = append(p.events, QualificationGranted{
		AssociateId: p.associate, Qualification: q.Name, ValidFrom: q.ValidFrom, ValidUntil: q.ValidUntil,
		Version: p.version, OccurredAt: now,
	})
	return nil
}

// RevokeQualification takes the qualification away, expired or not. A name that is not held is
// ErrQualificationNotHeld. QualificationRevoked is raised.
func (p *WorkProfile) RevokeQualification(now time.Time, name shared.QualificationName) error {
	if now.IsZero() {
		return ErrInvalidInstant
	}
	if !name.Valid() {
		return shared.ErrInvalidQualificationName
	}
	if _, ok := p.qualifications[name]; !ok {
		return ErrQualificationNotHeld
	}
	delete(p.qualifications, name)
	p.bump(now)
	p.events = append(p.events, QualificationRevoked{
		AssociateId: p.associate, Qualification: name, Version: p.version, OccurredAt: now,
	})
	return nil
}

// Holds reports whether the associate holds the qualification on the day: the name is compared
// exactly (case included) and the day must lie between valid-from and valid-until, both inclusive.
func (p WorkProfile) Holds(name shared.QualificationName, on shared.LocalDate) bool {
	q, ok := p.qualifications[name]
	return ok && q.HeldOn(on)
}

// QualifiedOn returns the names of the qualifications valid on the day, sorted.
func (p WorkProfile) QualifiedOn(on shared.LocalDate) []shared.QualificationName {
	out := make([]shared.QualificationName, 0, len(p.qualifications))
	for name, q := range p.qualifications {
		if q.HeldOn(on) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

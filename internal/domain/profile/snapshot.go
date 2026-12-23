package profile

import (
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// QualificationSnapshot is the persisted form of one qualification. ValidUntil is empty when the
// qualification does not expire.
type QualificationSnapshot struct {
	Name       string
	ValidFrom  string
	ValidUntil string
}

// Snapshot is the persisted form of a WorkProfile. EngagementEndsOn is empty when there is none and
// the qualifications are sorted by name.
type Snapshot struct {
	AssociateId             string
	HomeSite                string
	Employment              string
	ContractedWeeklyMinutes int
	EngagementEndsOn        string
	Qualifications          []QualificationSnapshot
	Version                 int64
	RegisteredAt            time.Time
	UpdatedAt               time.Time
}

// Snapshot returns the persisted form of the profile. Pending events are not part of it.
func (p WorkProfile) Snapshot() Snapshot {
	quals := p.Qualifications()
	out := make([]QualificationSnapshot, 0, len(quals))
	for _, q := range quals {
		out = append(out, QualificationSnapshot{Name: q.Name.String(), ValidFrom: q.ValidFrom.String(), ValidUntil: optionalDate(q.ValidUntil)})
	}
	return Snapshot{
		AssociateId: p.associate.String(), HomeSite: p.contract.HomeSite.String(), Employment: string(p.contract.Employment),
		ContractedWeeklyMinutes: p.contract.WeeklyMinutes, EngagementEndsOn: optionalDate(p.contract.EngagementEndsOn),
		Qualifications: out, Version: int64(p.version), RegisteredAt: p.registeredAt, UpdatedAt: p.updatedAt,
	}
}

func optionalDate(d shared.LocalDate) string {
	if d.IsZero() {
		return ""
	}
	return d.String()
}

func parseOptionalDate(s string) (shared.LocalDate, error) {
	if s == "" {
		return shared.LocalDate{}, nil
	}
	return shared.ParseLocalDate(s)
}

// Restore rebuilds a profile from its snapshot and re-checks every invariant; any broken invariant
// is ErrInvalidSnapshot (wrapping the cause when there is one). The restored profile has no pending
// events.
func Restore(snap Snapshot) (*WorkProfile, error) {
	end, err := parseOptionalDate(snap.EngagementEndsOn)
	if err != nil {
		return nil, snapshotError(err)
	}
	c := Contract{
		HomeSite: shared.SiteCode(snap.HomeSite), Employment: EmploymentType(snap.Employment),
		WeeklyMinutes: snap.ContractedWeeklyMinutes, EngagementEndsOn: end,
	}
	p := &WorkProfile{
		associate: shared.AssociateId(snap.AssociateId), contract: c, version: shared.Version(snap.Version),
		registeredAt: snap.RegisteredAt, updatedAt: snap.UpdatedAt,
	}
	if err := p.validateShape(snap); err != nil {
		return nil, err
	}
	return p, nil
}

// validateShape checks the identity, the contract, the counters and the qualifications of a
// snapshot and fills the qualification set.
func (p *WorkProfile) validateShape(snap Snapshot) error {
	if !p.associate.Valid() {
		return snapshotError(shared.ErrInvalidAssociateId)
	}
	if err := p.contract.validate(); err != nil {
		return snapshotError(err)
	}
	if p.version < 1 || p.registeredAt.IsZero() || p.updatedAt.IsZero() || p.updatedAt.Before(p.registeredAt) {
		return ErrInvalidSnapshot
	}
	if len(snap.Qualifications) > MaxQualifications {
		return ErrInvalidSnapshot
	}
	p.qualifications = make(map[shared.QualificationName]Qualification, len(snap.Qualifications))
	for _, qs := range snap.Qualifications {
		q, err := restoreQualification(qs)
		if err != nil {
			return snapshotError(err)
		}
		if _, dup := p.qualifications[q.Name]; dup {
			return ErrInvalidSnapshot
		}
		p.qualifications[q.Name] = q
	}
	return nil
}

func restoreQualification(qs QualificationSnapshot) (Qualification, error) {
	from, err := shared.ParseLocalDate(qs.ValidFrom)
	if err != nil {
		return Qualification{}, err
	}
	until, err := parseOptionalDate(qs.ValidUntil)
	if err != nil {
		return Qualification{}, err
	}
	q := Qualification{Name: shared.QualificationName(qs.Name), ValidFrom: from, ValidUntil: until}
	return q, q.validate()
}

func snapshotError(cause error) error { return fmt.Errorf("%w: %w", ErrInvalidSnapshot, cause) }

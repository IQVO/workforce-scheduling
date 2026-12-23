package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
)

// A random sequence of commands over three associates. After every command: a refused one changed
// nothing, an effective one moved exactly one version and appended exactly the events it raises, and
// the profiles ListQualified serves on a day are the ones whose views hold the name on that day.
type serviceModel struct {
	e        *penv
	versions map[string]int64
	events   int
}

var (
	propIds   = []string{"A1", "A2", "a1"}
	propNames = []string{"Forklift", "forklift", "Reach"}
	// refusals are the answers a command may legitimately get in this sequence.
	refusals = []error{profile.ErrProfileExists, profile.ErrNoChange, profile.ErrQualificationNotHeld, profile.ErrQualificationExpired, ports.ErrNotFound}
)

func (m *serviceModel) command(t *rapid.T) {
	id := rapid.SampledFrom(propIds).Draw(t, "associate")
	name := rapid.SampledFrom(propNames).Draw(t, "name")
	day := fmt.Sprintf("2026-12-%02d", rapid.IntRange(15, 28).Draw(t, "day"))
	ctx := context.Background()
	var err error
	raised := 0
	switch rapid.IntRange(0, 3).Draw(t, "command") {
	case 0:
		_, err = m.e.svc.RegisterProfile(ctx, employeeCmd(id))
	case 1:
		_, err = m.e.svc.GrantQualification(ctx, usecases.GrantQualificationCmd{AssociateId: id, Qualification: name, ValidFrom: "2026-12-15", ValidUntil: day})
		raised = 1
	case 2:
		_, err = m.e.svc.RevokeQualification(ctx, id, name)
		raised = 1
	default:
		spec := agencyCmd(id).ProfileContractSpec
		spec.EngagementEndsOn = day
		_, err = m.e.svc.ChangeProfileContract(ctx, usecases.ChangeProfileContractCmd{AssociateId: id, ProfileContractSpec: spec})
	}
	if err != nil {
		m.refused(t, id, err)
		return
	}
	if got := m.version(id); got != m.versions[id]+1 {
		t.Fatalf("version of %s = %d after %d", id, got, m.versions[id])
	}
	m.versions[id]++
	m.events += raised
	if len(m.e.store.Appended()) != m.events {
		t.Fatalf("%d events appended, model %d", len(m.e.store.Appended()), m.events)
	}
}

func (m *serviceModel) refused(t *rapid.T, id string, err error) {
	t.Helper()
	if !slices.ContainsFunc(refusals, func(want error) bool { return errors.Is(err, want) }) {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(m.e.store.Appended()) != m.events || m.version(id) != m.versions[id] {
		t.Fatalf("a refused command changed the store: %v", err)
	}
}

// version is the stored version of a profile, 0 when there is none.
func (m *serviceModel) version(id string) int64 {
	v, err := m.e.svc.GetProfile(context.Background(), id)
	if err != nil {
		return 0
	}
	return v.Version
}

func (m *serviceModel) checkQualified(t *rapid.T) {
	name := rapid.SampledFrom(propNames).Draw(t, "qualification")
	on := fmt.Sprintf("2026-12-%02d", rapid.IntRange(14, 29).Draw(t, "on"))
	page, err := m.e.svc.ListQualified(context.Background(), usecases.QualifiedQuery{Qualification: name, On: on})
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, id := range slices.Sorted(slices.Values(propIds)) {
		v, err := m.e.svc.GetProfile(context.Background(), id)
		if err != nil {
			continue
		}
		if slices.ContainsFunc(v.Qualifications, func(q views.QualificationView) bool {
			return q.Name == name && q.ValidFrom <= on && (q.ValidUntil == "" || on <= q.ValidUntil)
		}) {
			want = append(want, id)
		}
	}
	if got := itemIds(page); !slices.Equal(got, want) {
		t.Fatalf("ListQualified(%s, %s) = %v, views say %v", name, on, got, want)
	}
}

func TestPropProfileServiceKeepsItsPromises(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		m := &serviceModel{e: newProfileEnv(t), versions: map[string]int64{}}
		rt.Repeat(map[string]func(*rapid.T){"": m.checkQualified, "command": m.command})
	})
}

package profile_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The model: the qualification set as a plain map, the contract as the four fields, the counters
// and the events the model expects to be pending.
var (
	modelNames = []shared.QualificationName{"Forklift", "forklift", "Reach", "Pick-L2", "Zeta"}
	modelFirst = shared.LocalDate{Year: 2026, Month: time.December, Day: 10}
)

type modelWindow struct{ from, until int } // day offsets from modelFirst; until -1 = no end

type profModel struct {
	contract profile.Contract
	quals    map[shared.QualificationName]modelWindow
	version  int64
	updated  time.Time
	pending  []profile.Event
}

type profHarness struct {
	p *profile.WorkProfile
	m *profModel
	n int // commands issued, to move the clock
}

func dayAt(offset int) shared.LocalDate { return modelFirst.AddDays(offset) }

func (w modelWindow) heldOn(offset int) bool {
	return offset >= w.from && (w.until < 0 || offset <= w.until)
}

func (h *profHarness) now() time.Time {
	h.n++
	return t0.Add(time.Duration(h.n) * time.Minute)
}

func (h *profHarness) refused(t *rapid.T, what string, before profile.Snapshot, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: error = %v, want %v", what, err, want)
	}
	if !reflect.DeepEqual(h.p.Snapshot(), before) {
		t.Fatalf("%s: a refused command changed the profile", what)
	}
}

func (h *profHarness) check(t *rapid.T) {
	t.Helper()
	if int64(h.p.Version()) != h.m.version || h.p.Contract() != h.m.contract || !h.p.UpdatedAt().Equal(h.m.updated) {
		t.Fatalf("version %d contract %+v updated %v; model %d %+v %v", h.p.Version(), h.p.Contract(), h.p.UpdatedAt(), h.m.version, h.m.contract, h.m.updated)
	}
	if len(h.p.Qualifications()) != len(h.m.quals) {
		t.Fatalf("%d qualifications, model %d", len(h.p.Qualifications()), len(h.m.quals))
	}
	for offset := -2; offset <= 16; offset++ {
		var want []shared.QualificationName
		for _, name := range modelNames {
			w, ok := h.m.quals[name]
			if got := h.p.Holds(name, dayAt(offset)); got != (ok && w.heldOn(offset)) {
				t.Fatalf("Holds(%s, +%d) = %v, model %v", name, offset, got, ok && w.heldOn(offset))
			}
			if ok && w.heldOn(offset) {
				want = append(want, name)
			}
		}
		slices.Sort(want)
		if got := h.p.QualifiedOn(dayAt(offset)); !slices.Equal(got, append([]shared.QualificationName{}, want...)) {
			t.Fatalf("QualifiedOn(+%d) = %v, model %v", offset, got, want)
		}
	}
	back, err := profile.Restore(h.p.Snapshot())
	if err != nil || !reflect.DeepEqual(back.Snapshot(), h.p.Snapshot()) {
		t.Fatalf("snapshot round trip: %v", err)
	}
}

func (h *profHarness) changeContract(t *rapid.T) {
	c := profile.Contract{
		HomeSite:      rapid.SampledFrom([]shared.SiteCode{"WH1", "WH2"}).Draw(t, "site"),
		Employment:    rapid.SampledFrom([]profile.EmploymentType{profile.Employee, profile.Agency, "OTHER"}).Draw(t, "employment"),
		WeeklyMinutes: rapid.SampledFrom([]int{-1, 0, 2400, 4200, 4201}).Draw(t, "minutes"),
	}
	if rapid.Bool().Draw(t, "hasEnd") {
		c.EngagementEndsOn = dayAt(rapid.IntRange(0, 30).Draw(t, "end"))
	}
	before, now := h.p.Snapshot(), h.now()
	err := h.p.ChangeContract(now, c)
	switch {
	case c.Employment != profile.Employee && c.Employment != profile.Agency:
		h.refused(t, "ChangeContract", before, err, profile.ErrInvalidEmploymentType)
	case c.WeeklyMinutes < 0 || c.WeeklyMinutes > 4200:
		h.refused(t, "ChangeContract", before, err, profile.ErrInvalidContractedMinutes)
	case c.Employment == profile.Agency && c.EngagementEndsOn.IsZero():
		h.refused(t, "ChangeContract", before, err, profile.ErrEngagementEndRequired)
	case c.Employment == profile.Employee && !c.EngagementEndsOn.IsZero():
		h.refused(t, "ChangeContract", before, err, profile.ErrEngagementEndForbidden)
	case c == h.m.contract:
		h.refused(t, "ChangeContract", before, err, profile.ErrNoChange)
	default:
		if err != nil {
			t.Fatalf("ChangeContract(%+v): %v", c, err)
		}
		h.m.contract, h.m.version, h.m.updated = c, h.m.version+1, now
	}
}

func (h *profHarness) grant(t *rapid.T) {
	name := rapid.SampledFrom(modelNames).Draw(t, "name")
	w := modelWindow{from: rapid.IntRange(0, 10).Draw(t, "from"), until: -1}
	if rapid.Bool().Draw(t, "hasUntil") {
		w.until = rapid.IntRange(0, 14).Draw(t, "until")
	}
	todayOffset := rapid.IntRange(0, 12).Draw(t, "today")
	q := profile.Qualification{Name: name, ValidFrom: dayAt(w.from)}
	if w.until >= 0 {
		q.ValidUntil = dayAt(w.until)
	}
	before, now := h.p.Snapshot(), h.now()
	err := h.p.GrantQualification(now, dayAt(todayOffset), q)
	held, isHeld := h.m.quals[name]
	switch {
	case w.until >= 0 && w.until < w.from:
		h.refused(t, "Grant", before, err, profile.ErrInvalidQualificationWindow)
	case w.until >= 0 && w.until < todayOffset:
		h.refused(t, "Grant", before, err, profile.ErrQualificationExpired)
	case isHeld && held == w:
		h.refused(t, "Grant", before, err, profile.ErrNoChange)
	default:
		if err != nil {
			t.Fatalf("Grant(%+v today +%d): %v", q, todayOffset, err)
		}
		h.m.quals[name], h.m.version, h.m.updated = w, h.m.version+1, now
		h.m.pending = append(h.m.pending, profile.QualificationGranted{
			AssociateId: h.p.AssociateId(), Qualification: name, ValidFrom: q.ValidFrom, ValidUntil: q.ValidUntil,
			Version: shared.Version(h.m.version), OccurredAt: now,
		})
	}
}

func (h *profHarness) revoke(t *rapid.T) {
	name := rapid.SampledFrom(modelNames).Draw(t, "name")
	before, now := h.p.Snapshot(), h.now()
	err := h.p.RevokeQualification(now, name)
	if _, held := h.m.quals[name]; !held {
		h.refused(t, "Revoke", before, err, profile.ErrQualificationNotHeld)
		return
	}
	if err != nil {
		t.Fatalf("Revoke(%s): %v", name, err)
	}
	delete(h.m.quals, name)
	h.m.version, h.m.updated = h.m.version+1, now
	h.m.pending = append(h.m.pending, profile.QualificationRevoked{
		AssociateId: h.p.AssociateId(), Qualification: name, Version: shared.Version(h.m.version), OccurredAt: now,
	})
}

func (h *profHarness) pull(t *rapid.T) {
	got := h.p.PullEvents()
	if !reflect.DeepEqual(got, h.m.pending) && (len(got) != 0 || len(h.m.pending) != 0) {
		t.Fatalf("PullEvents = %+v, model %+v", got, h.m.pending)
	}
	var last shared.Version
	for _, ev := range got {
		v := eventVersion(ev)
		if v <= last {
			t.Fatalf("event versions must rise: %d after %d", v, last)
		}
		last = v
	}
	h.m.pending = nil
	if again := h.p.PullEvents(); again != nil {
		t.Fatalf("a second PullEvents returned %v", again)
	}
}

func eventVersion(ev profile.Event) shared.Version {
	switch e := ev.(type) {
	case profile.QualificationGranted:
		return e.Version
	case profile.QualificationRevoked:
		return e.Version
	}
	return 0
}

func TestPropWorkProfileAgainstAModel(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p, err := profile.Register(t0, "A100", employee())
		if err != nil {
			t.Fatal(err)
		}
		h := &profHarness{p: p, m: &profModel{contract: employee(), quals: map[shared.QualificationName]modelWindow{}, version: 1, updated: t0}}
		t.Repeat(map[string]func(*rapid.T){
			"":               h.check,
			"changeContract": h.changeContract,
			"grant":          h.grant,
			"revoke":         h.revoke,
			"pullEvents":     h.pull,
		})
	})
}

// Whatever order the 64 slots fill in, the 65th distinct name is refused and a snapshot of the full
// profile restores.
func TestPropTheSixtyFifthQualificationIsRefused(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := registered(t)
		extra := rapid.IntRange(1, 6).Draw(t, "extra")
		for i := range profile.MaxQualifications + extra {
			q := profile.Qualification{Name: shared.QualificationName(fmt.Sprintf("N%03d", i)), ValidFrom: day(t, "2026-01-01")}
			err := p.GrantQualification(t0, day(t, today), q)
			if i < profile.MaxQualifications && err != nil || i >= profile.MaxQualifications && !errors.Is(err, profile.ErrTooManyQualifications) {
				t.Fatalf("grant %d: %v", i, err)
			}
		}
		if len(p.Qualifications()) != profile.MaxQualifications || int(p.Version()) != 1+profile.MaxQualifications {
			t.Fatalf("%d qualifications at version %d", len(p.Qualifications()), p.Version())
		}
		if _, err := profile.Restore(p.Snapshot()); err != nil {
			t.Fatal(err)
		}
	})
}

package schedule_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var people = []shared.AssociateId{"A1", "A2", "A3"}

// drawWorld builds a small world: ten shifts over 16 days around a two-week period (some of another site, some
// cancelled), three associates (one may be based elsewhere, one holds a qualification for a few days, one
// is blocked a day), a booking in another schedule here and there and a policy that may be absent.
func drawWorld(t *rapid.T) (*world, []shared.ScheduledShiftId) {
	w := newWorld(t)
	w.key = schedule.ScheduleKey{Site: site, From: day(t, "2026-12-21"), To: day(t, "2027-01-03")}
	var ids []shared.ScheduledShiftId
	for i := range 10 {
		date := day(t, "2026-12-19").AddDays(rapid.IntRange(0, 16).Draw(t, fmt.Sprintf("day%d", i)))
		start := rapid.IntRange(0, 23).Draw(t, fmt.Sprintf("start%d", i))
		length := rapid.IntRange(1, 12).Draw(t, fmt.Sprintf("len%d", i))
		at := site
		if rapid.IntRange(0, 9).Draw(t, fmt.Sprintf("site%d", i)) == 0 {
			at = "WH2"
		}
		sh := w.shiftAt(at, date.String(), fmt.Sprintf("%02d:00", start), fmt.Sprintf("%02d:00", (start+length)%24))
		if rapid.IntRange(0, 9).Draw(t, fmt.Sprintf("cancel%d", i)) == 0 {
			w.cancel(sh)
		}
		ids = append(ids, sh)
	}
	for _, p := range people {
		w.person(p.String())
	}
	if rapid.Bool().Draw(t, "away") {
		w.edit("A3", func(f *schedule.AssociateFact) { f.HomeSite = "WH2" })
	}
	w.qualify("A2", "P", day(t, "2026-12-24").String(), day(t, "2026-12-31").String())
	blockStart := w.local(day(t, "2026-12-26").AddDays(rapid.IntRange(0, 6).Draw(t, "block")), "00:00")
	w.edit("A1", func(f *schedule.AssociateFact) {
		f.Blocked = []schedule.Window{{Start: blockStart, End: blockStart.Add(20 * time.Hour)}}
	})
	away := w.local(day(t, "2026-12-20").AddDays(rapid.IntRange(0, 12).Draw(t, "away")), "00:00")
	w.edit("A2", func(f *schedule.AssociateFact) {
		f.TimeOff = []schedule.Window{{Start: away, End: away.Add(time.Duration(rapid.IntRange(1, 40).Draw(t, "awayHours")) * time.Hour)}}
	})
	for i := range rapid.IntRange(0, 3).Draw(t, "others") {
		d := day(t, "2026-12-19").AddDays(rapid.IntRange(0, 16).Draw(t, fmt.Sprintf("od%d", i)))
		w.elsewhere(people[rapid.IntRange(0, 2).Draw(t, fmt.Sprintf("ow%d", i))], d.String(), fmt.Sprintf("%02d:00", rapid.IntRange(0, 20).Draw(t, fmt.Sprintf("os%d", i))), "23:30")
	}
	if rapid.IntRange(0, 4).Draw(t, "policy") == 0 {
		w.facts.Rules = nil
	} else {
		w.facts.Rules.MinRestMinutes = rapid.SampledFrom([]int{0, 300, 660}).Draw(t, "rest")
		w.facts.Rules.MaxWeeklyMinutes = rapid.SampledFrom([]int{480, 960, 2400, 10080}).Draw(t, "weekly")
		w.facts.Rules.MaxConsecutiveDays = rapid.SampledFrom([]int{1, 2, 3, 31}).Draw(t, "days")
		w.facts.Rules.PublishNoticeDays = rapid.IntRange(0, 4).Draw(t, "notice")
	}
	return w, ids
}

// model is what the test expects of the aggregate: the roster, the version and whether it is published.
type model struct {
	w         *world
	roster    map[[2]string]shared.QualificationName
	version   int64
	published bool
}

func (m *model) slots(a shared.AssociateId, except [2]string) []naiveShift {
	var out []naiveShift
	for k := range m.roster {
		if k[0] == a.String() && k != except {
			f := m.w.facts.Shifts[shared.ScheduledShiftId(k[1])]
			out = append(out, naiveShift{f.Date, f.Window})
		}
	}
	for _, b := range m.w.facts.Associates[a].Others {
		out = append(out, naiveShift{b.Date, b.Window})
	}
	return out
}

// expectAssign is the error the oracle expects of an assignment, nil when it is allowed.
func (m *model) expectAssign(a shared.AssociateId, sh shared.ScheduledShiftId, path shared.QualificationName) error {
	k := [2]string{a.String(), sh.String()}
	if _, dup := m.roster[k]; dup {
		return schedule.ErrAlreadyAssigned
	}
	f, ok := m.w.facts.Shifts[sh]
	switch {
	case !ok:
		return schedule.ErrShiftNotSchedulable
	case f.Site != site:
		return schedule.ErrShiftOutsideSite
	case f.Date.Before(day(m.w.t, "2026-12-21")) || f.Date.After(day(m.w.t, "2027-01-03")):
		return schedule.ErrShiftOutsidePeriod
	case f.Cancelled:
		return schedule.ErrShiftNotSchedulable
	}
	af, known := m.w.facts.Associates[a]
	if !known {
		return schedule.ErrNoProfile
	}
	held := false
	for _, q := range af.Qualifications {
		held = held || (q.Name == path && !f.Date.Before(q.ValidFrom) && !f.Date.After(q.ValidUntil))
	}
	if bs := naiveBreaks(af.HomeSite, site, naiveShift{f.Date, f.Window}, path, held, af.Blocked, af.TimeOff, m.slots(a, k), m.w.facts.Rules); len(bs) > 0 {
		return bs[0]
	}
	return nil
}

// expectPublish is how many violations the oracle counts in the roster, in all.
func (m *model) expectPublish() int {
	total := 0
	for k, path := range m.roster {
		a := shared.AssociateId(k[0])
		f, ok := m.w.facts.Shifts[shared.ScheduledShiftId(k[1])]
		af, known := m.w.facts.Associates[a]
		switch {
		case !ok || f.Cancelled:
			total++
		case !known:
			total++
		default:
			held := false
			for _, q := range af.Qualifications {
				held = held || (q.Name == path && !f.Date.Before(q.ValidFrom) && !f.Date.After(q.ValidUntil))
			}
			total += len(naiveBreaks(af.HomeSite, site, naiveShift{f.Date, f.Window}, path, held, af.Blocked, af.TimeOff, m.slots(a, k), m.w.facts.Rules))
		}
	}
	return total
}

// run is one random sequence: the aggregate, the model it must agree with and the clock.
type run struct {
	t   *rapid.T
	w   *world
	s   *schedule.WorkSchedule
	m   *model
	ids []shared.ScheduledShiftId
	now time.Time
}

func TestPropWorkScheduleAgainstABruteForceOracle(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		w, ids := drawWorld(t)
		r := &run{t: t, w: w, s: w.open(), ids: ids, now: t0, m: &model{w: w, roster: map[[2]string]shared.QualificationName{}, version: 1}}
		for step := range rapid.IntRange(5, 40).Draw(t, "steps") {
			r.now = r.now.Add(time.Minute)
			who := people[rapid.IntRange(0, 2).Draw(t, "who")]
			sh := ids[rapid.IntRange(0, 9).Draw(t, "shift")]
			if rapid.IntRange(0, 19).Draw(t, "ghost") == 0 {
				sh = id(900)
			}
			switch rapid.IntRange(0, 9).Draw(t, "op") {
			case 0, 1, 2, 3, 4, 5:
				r.assign(step, who, sh)
			case 6, 7, 8:
				r.unassign(step, who, sh)
			default:
				r.publish(step, sh)
			}
			r.agree(step)
		}
	})
}

func (r *run) assign(step int, who shared.AssociateId, sh shared.ScheduledShiftId) {
	path := rapid.SampledFrom([]shared.QualificationName{"", "", "P"}).Draw(r.t, "path")
	want := r.m.expectAssign(who, sh, path)
	got := r.s.Assign(schedule.Assignment{Associate: who, Shift: sh, IntendedPath: path}, r.w.facts, r.now)
	if want == nil && got != nil || want != nil && !errors.Is(got, want) {
		r.t.Fatalf("step %d assign: got %v, the oracle says %v", step, got, want)
	}
	evs := r.s.PullEvents()
	switch {
	case got != nil || !r.m.published:
		if len(evs) != 0 {
			r.t.Fatalf("step %d assign: events %v", step, evs)
		}
	default:
		if ev, ok := firstOf[schedule.AssociateScheduled](evs); len(evs) != 1 || !ok || int64(ev.Version) != r.m.version+1 {
			r.t.Fatalf("step %d assign: events %v, want one at version %d", step, evs, r.m.version+1)
		}
	}
	if want == nil {
		r.m.roster[[2]string{who.String(), sh.String()}] = path
		r.m.version++
	}
}

func (r *run) unassign(step int, who shared.AssociateId, sh shared.ScheduledShiftId) {
	k := [2]string{who.String(), sh.String()}
	_, there := r.m.roster[k]
	got := r.s.Unassign(who, sh, r.w.facts, r.now)
	if there != (got == nil) || (!there && !errors.Is(got, schedule.ErrNotAssigned)) {
		r.t.Fatalf("step %d unassign %v: got %v, assigned %v", step, k, got, there)
	}
	evs := r.s.PullEvents()
	if wantEvents := there && r.m.published; wantEvents != (len(evs) == 1) || len(evs) > 1 {
		r.t.Fatalf("step %d unassign %v: events %v", step, k, evs)
	}
	if !there {
		return
	}
	delete(r.m.roster, k)
	r.m.version++
	if ev, ok := firstOf[schedule.AssociateUnscheduled](evs); r.m.published && (!ok || int64(ev.Version) != r.m.version) {
		r.t.Fatalf("step %d unassign %v: events %v", step, k, evs)
	}
}

// publish may first let the calendar cancel a shift after it was assigned, then publishes when the model has not.
func (r *run) publish(step int, sh shared.ScheduledShiftId) {
	if rapid.Bool().Draw(r.t, "cancel") {
		r.w.cancel(sh)
	}
	if r.m.published {
		return
	}
	want := r.m.expectPublish()
	got := r.s.Publish(r.w.facts, r.now)
	np, listed := schedule.AsNotPublishable(got)
	if (want == 0) != (got == nil) || (want > 0 && (!listed || np.Total != want)) {
		r.t.Fatalf("step %d publish: got %v, the oracle counts %d violations", step, got, want)
	}
	evs := r.s.PullEvents()
	if want > 0 {
		if len(evs) != 0 {
			r.t.Fatalf("step %d: a refused publication raised %v", step, evs)
		}
		return
	}
	r.m.published = true
	r.m.version++
	pub, ok := firstOf[schedule.SchedulePublished](evs)
	if len(evs) != 1+len(r.m.roster) || !ok || int64(pub.Version) != r.m.version || pub.AssignmentCount != len(r.m.roster) {
		r.t.Fatalf("step %d: publication events %v", step, evs)
	}
}

// agree compares the aggregate with the model after every step and checks that its snapshot restores.
func (r *run) agree(step int) {
	if r.s.Version() != shared.Version(r.m.version) || len(r.s.Entries()) != len(r.m.roster) {
		r.t.Fatalf("step %d: version %d roster %d, model %d and %d", step, r.s.Version(), len(r.s.Entries()), r.m.version, len(r.m.roster))
	}
	for k, path := range r.m.roster {
		if !r.s.Has(shared.AssociateId(k[0]), shared.ScheduledShiftId(k[1])) {
			r.t.Fatalf("step %d: %v missing (path %q)", step, k, path)
		}
	}
	if back, err := schedule.Restore(r.s.Snapshot()); err != nil || back.Version() != r.s.Version() {
		r.t.Fatalf("step %d: a live schedule does not restore: %v", step, err)
	}
}

func firstOf[T any](evs []schedule.Event) (T, bool) {
	var zero T
	if len(evs) == 0 {
		return zero, false
	}
	ev, ok := evs[0].(T)
	return ev, ok
}

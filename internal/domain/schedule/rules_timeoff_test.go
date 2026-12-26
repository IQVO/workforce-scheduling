package schedule_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

func TestAnAssociateIsNotAssignedInsideApprovedTimeOff(t *testing.T) {
	w := newWorld(t)
	w.facts.Rules.MinRestMinutes = 0
	a := w.person("A1")
	sh := w.shift("2026-12-21", "08:00", "16:00")
	shift := w.facts.Shifts[sh].Window
	for name, tc := range map[string]struct {
		off schedule.Window
		err error
	}{
		"one minute inside at the start": {schedule.Window{Start: t0.Add(-time.Hour), End: shift.Start.Add(time.Minute)}, schedule.ErrAssignmentInsideTimeOff},
		"one minute inside at the end":   {schedule.Window{Start: shift.End.Add(-time.Minute), End: t0.Add(24 * time.Hour)}, schedule.ErrAssignmentInsideTimeOff},
		"ending when the shift starts":   {schedule.Window{Start: t0.Add(-time.Hour), End: shift.Start}, nil},
		"starting when the shift ends":   {schedule.Window{Start: shift.End, End: t0.Add(48 * time.Hour)}, nil},
		"the same window":                {shift, schedule.ErrAssignmentInsideTimeOff},
		"inside the shift":               {schedule.Window{Start: shift.Start.Add(time.Hour), End: shift.End.Add(-time.Hour)}, schedule.ErrAssignmentInsideTimeOff},
		"a week around it":               {schedule.Window{Start: shift.Start.Add(-72 * time.Hour), End: shift.End.Add(72 * time.Hour)}, schedule.ErrAssignmentInsideTimeOff},
		"the day before":                 {schedule.Window{Start: shift.Start.Add(-24 * time.Hour), End: shift.End.Add(-24 * time.Hour)}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			w.edit(a, func(f *schedule.AssociateFact) { f.TimeOff = []schedule.Window{tc.off} })
			assertErr(t, w.open().Assign(put(a, sh), w.facts, t0), tc.err)
		})
	}
	// Any of the windows counts, not the first.
	w.edit(a, func(f *schedule.AssociateFact) {
		f.TimeOff = []schedule.Window{{Start: t0.Add(-time.Hour), End: t0}, shift}
	})
	assertErr(t, w.open().Assign(put(a, sh), w.facts, t0), schedule.ErrAssignmentInsideTimeOff)
}

func TestTimeOffOfAnotherAssociateBlocksNobodyElse(t *testing.T) {
	w := newWorld(t)
	a, b := w.person("A1"), w.person("A2")
	sh := w.shift("2026-12-21", "08:00", "16:00")
	w.edit(a, func(f *schedule.AssociateFact) { f.TimeOff = []schedule.Window{w.facts.Shifts[sh].Window} })
	s := w.open()
	must(t, s.Assign(put(b, sh), w.facts, t0))
	assertErr(t, s.Assign(put(a, sh), w.facts, t0), schedule.ErrAssignmentInsideTimeOff)
	if len(s.Entries()) != 1 || s.Has(a, sh) {
		t.Fatalf("a refused assignment is not kept: %+v", s.Entries())
	}
}

func TestTimeOffIsASeparateReasonFromAnUnavailableWindow(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	sh := w.shift("2026-12-21", "08:00", "16:00")
	window := w.facts.Shifts[sh].Window
	w.edit(a, func(f *schedule.AssociateFact) {
		f.Blocked, f.TimeOff = []schedule.Window{window}, []schedule.Window{window}
	})
	assertErr(t, w.open().Assign(put(a, sh), w.facts, t0), schedule.ErrAssociateUnavailable) // the blocked window is first
	w.edit(a, func(f *schedule.AssociateFact) { f.Blocked = nil })
	err := w.open().Assign(put(a, sh), w.facts, t0)
	assertErr(t, err, schedule.ErrAssignmentInsideTimeOff)
	if isErr(err, schedule.ErrAssociateUnavailable) {
		t.Fatal("time off is not an unavailable window")
	}
	w.edit(a, func(f *schedule.AssociateFact) { f.TimeOff = nil })
	w.elsewhere(a, "2026-12-21", "10:00", "12:00")
	w.edit(a, func(f *schedule.AssociateFact) { f.TimeOff = []schedule.Window{window} })
	assertErr(t, w.open().Assign(put(a, sh), w.facts, t0), schedule.ErrAssignmentInsideTimeOff) // the time off comes before the double booking
}

func TestPublicationListsTheAssignmentsInsideApprovedTimeOff(t *testing.T) {
	w := newWorld(t)
	w.facts.Rules.MinRestMinutes = 0
	a, b := w.person("A1"), w.person("A2")
	s1, s2, s3 := w.shift("2026-12-21", "08:00", "16:00"), w.shift("2026-12-22", "08:00", "16:00"), w.shift("2026-12-23", "08:00", "16:00")
	s := w.open()
	must(t, s.Assign(put(a, s1), w.facts, t0))
	must(t, s.Assign(put(a, s2), w.facts, t0))
	must(t, s.Assign(put(b, s2), w.facts, t0))
	must(t, s.Assign(put(a, s3), w.facts, t0))
	// The time off is approved after the draft was made: the assignments inside it are found at publication.
	w.edit(a, func(f *schedule.AssociateFact) {
		f.TimeOff = []schedule.Window{{Start: w.facts.Shifts[s2].Window.Start, End: w.facts.Shifts[s3].Window.End}}
	})
	err := s.Publish(w.facts, t0.Add(time.Hour))
	np, ok := schedule.AsNotPublishable(err)
	if !ok || np.Total != 2 || len(np.Violations) != 2 {
		t.Fatalf("err = %v", err)
	}
	for i, shift := range []string{string(s2), string(s3)} {
		v := np.Violations[i]
		if !isErr(v.Err, schedule.ErrAssignmentInsideTimeOff) || v.Associate != a || v.Shift.String() != shift {
			t.Fatalf("violation %d = %+v", i, v)
		}
	}
	if s.Status() != schedule.StatusDraft || s.Version() != 5 || len(s.PullEvents()) != 0 {
		t.Fatalf("a refused publication changes nothing: %+v", s.Snapshot())
	}
	w.edit(a, func(f *schedule.AssociateFact) { f.TimeOff = nil })
	must(t, s.Publish(w.facts, t0.Add(time.Hour)))
}

func TestAnAssignmentIntoAPublishedScheduleInsideTimeOffIsRefused(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	s1, s2 := w.shift("2026-12-21", "08:00", "16:00"), w.shift("2026-12-24", "08:00", "16:00")
	s := w.published(put(a, s1))
	w.edit(a, func(f *schedule.AssociateFact) { f.TimeOff = []schedule.Window{w.facts.Shifts[s2].Window} })
	assertErr(t, s.Assign(put(a, s2), w.facts, t0.Add(time.Hour)), schedule.ErrAssignmentInsideTimeOff)
	if s.Version() != 3 || len(s.PullEvents()) != 0 || s.Has(a, s2) {
		t.Fatalf("a refused amendment changes nothing and raises nothing: %+v", s.Snapshot())
	}
	// Removing an assignment is never refused for time off: it is how the planner clears the way.
	w.edit(a, func(f *schedule.AssociateFact) { f.TimeOff = []schedule.Window{w.facts.Shifts[s1].Window} })
	must(t, s.Unassign(a, s1, w.facts, t0.Add(time.Hour)))
}

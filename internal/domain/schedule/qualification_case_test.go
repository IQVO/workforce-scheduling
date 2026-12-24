package schedule_test

import (
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
)

// The name of a qualification is compared byte for byte, case included (ADR 0010): Forklift is not forklift.
func TestAQualificationNameIsComparedByteForByte(t *testing.T) {
	w := newWorld(t)
	a := w.person("A1")
	w.qualify(a, "Forklift", "2026-12-01", "2027-12-31")
	sh := w.shiftAt(site, "2026-12-28", "08:00", "16:00")
	s := w.open()
	assertErr(t, s.Assign(schedule.Assignment{Associate: a, Shift: sh, IntendedPath: "forklift"}, w.facts, t0), schedule.ErrQualificationMissing)
	assertErr(t, s.Assign(schedule.Assignment{Associate: a, Shift: sh, IntendedPath: "FORKLIFT"}, w.facts, t0), schedule.ErrQualificationMissing)
	must(t, s.Assign(schedule.Assignment{Associate: a, Shift: sh, IntendedPath: "Forklift"}, w.facts, t0))
}

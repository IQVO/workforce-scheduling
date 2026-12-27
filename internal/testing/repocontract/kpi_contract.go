// The contract of the KPI projection and its reader (kpi_contract_reports.go holds the cases), run by the in-memory twin and by the Postgres
// adapter of the analytical database alike.

package repocontract

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// KPIEnv is one fresh, empty KPI store: the projection that writes it and the reader that serves the reports.
type KPIEnv struct {
	Projection ports.KPIProjection
	Reader     ports.KPIReader
}

// KPIFactory builds a fresh KPIEnv per test.
type KPIFactory func(t *testing.T) KPIEnv

// kpiCase is one case of the suite.
type kpiCase struct {
	name string
	run  func(*testing.T, *kpiHarness)
}

// RunKPIContract runs the whole KPI contract against fresh stores.
func RunKPIContract(t *testing.T, f KPIFactory) {
	t.Helper()
	for _, c := range kpiCases() {
		t.Run(c.name, func(t *testing.T) { c.run(t, newKPIHarness(t, f(t))) })
	}
}

func kpiCases() []kpiCase {
	var all []kpiCase
	for _, group := range [][]kpiCase{kpiClaimCases(), kpiCoverageCases(), kpiStabilityCases(), kpiAdherenceCases(), kpiFlexCases(), kpiPagingCases(), kpiOvertimeCases(), kpiGapCases()} {
		all = append(all, group...)
	}
	return all
}

// KPIDay is the first day of the windows of the suite, a Monday.
var KPIDay = shared.LocalDate{Year: 2027, Month: 1, Day: 4}

// kpiNoon is the instant the suite reads as of unless it says otherwise: after every shift of the suite has started.
var kpiNoon = time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)

type kpiHarness struct {
	t    *testing.T
	env  KPIEnv
	seq  int
	site shared.SiteCode
}

func newKPIHarness(t *testing.T, env KPIEnv) *kpiHarness {
	return &kpiHarness{t: t, env: env, site: "WH1"}
}

// shiftID is the id of the n-th shift of the suite.
func kpiShift(n int) shared.ScheduledShiftId {
	return shared.ScheduledShiftId(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5d-%012x", n))
}

// apply sends a fact under a fresh event id and returns whether the store applied it.
func (h *kpiHarness) apply(f kpi.Fact) bool {
	h.t.Helper()
	h.seq++
	return h.applyAs(fmt.Sprintf("evt-%d", h.seq), f)
}

func (h *kpiHarness) applyAs(id string, f kpi.Fact) bool {
	h.t.Helper()
	at := time.Date(2027, 1, 1, 0, 0, h.seq, 0, time.UTC)
	applied, err := h.env.Projection.Apply(context.Background(), repository.KPIEvent{ID: id, Type: "test.Type", Time: at}, f)
	if err != nil {
		h.t.Fatalf("Apply(%s): %v", id, err)
	}
	return applied
}

func (h *kpiHarness) shift(n, dayOffset int, code string, version int64, cancelled bool) {
	h.t.Helper()
	h.apply(kpi.ShiftFact{Shift: kpiShift(n), Site: h.site, Date: KPIDay.AddDays(dayOffset), Code: shared.ShiftCode(code), Cancelled: cancelled, Version: version})
}

func (h *kpiHarness) filter(from, to int) repository.KPIFilter {
	w, err := kpi.NewWindow(KPIDay.AddDays(from), KPIDay.AddDays(to))
	if err != nil {
		h.t.Fatal(err)
	}
	return repository.KPIFilter{Site: h.site, Window: w, AsOf: kpiNoon, Limit: 1000}
}

func (h *kpiHarness) coverage(f repository.KPIFilter) []kpi.CoverageRow {
	h.t.Helper()
	rows, err := h.env.Reader.Coverage(context.Background(), f)
	if err != nil {
		h.t.Fatal(err)
	}
	return rows
}

func (h *kpiHarness) stability(f repository.KPIFilter) []kpi.StabilityRow {
	h.t.Helper()
	rows, err := h.env.Reader.Stability(context.Background(), f)
	if err != nil {
		h.t.Fatal(err)
	}
	return rows
}

func (h *kpiHarness) adherence(f repository.KPIFilter) []kpi.AdherenceRow {
	h.t.Helper()
	rows, err := h.env.Reader.Adherence(context.Background(), f)
	if err != nil {
		h.t.Fatal(err)
	}
	return rows
}

func (h *kpiHarness) flex(f repository.KPIFilter) []kpi.FlexRow {
	h.t.Helper()
	rows, err := h.env.Reader.Flex(context.Background(), f)
	if err != nil {
		h.t.Fatal(err)
	}
	return rows
}

func (h *kpiHarness) summary(f repository.KPIFilter) kpi.Summary {
	h.t.Helper()
	s, err := h.env.Reader.Summary(context.Background(), f)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

func kpiFail[T comparable](t *testing.T, what string, got, want []T) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: got %d rows %+v, want %d %+v", what, len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s: row %d is %+v, want %+v", what, i, got[i], want[i])
		}
	}
}

func kpiClaimCases() []kpiCase {
	return []kpiCase{
		{"kpi-an-event-id-is-applied-once", func(t *testing.T, h *kpiHarness) {
			f := kpi.CoverageFact{Site: h.site, Shift: kpiShift(1), Path: "PICK", Required: 10, Published: 4, Version: 1}
			h.shift(1, 0, "S1", 1, false)
			if !h.applyAs("same", f) {
				t.Fatal("the first delivery was not applied")
			}
			// the same id again, even carrying other numbers, is a redelivery: nothing changes
			if h.applyAs("same", kpi.CoverageFact{Site: h.site, Shift: kpiShift(1), Path: "PICK", Required: 99, Published: 99, Version: 7}) {
				t.Fatal("the second delivery of one id was applied")
			}
			kpiFail(t, "coverage", h.coverage(h.filter(0, 6)), []kpi.CoverageRow{{Date: KPIDay, Path: "PICK", Required: 10, Published: 4, Counted: 4}})
		}},
		{"kpi-the-last-event-is-the-newest-time", func(t *testing.T, h *kpiHarness) {
			if _, known, err := h.env.Reader.LastEvent(context.Background()); err != nil || known {
				t.Fatalf("an empty store knows an event: %v %v", known, err)
			}
			h.shift(1, 0, "S1", 1, false)
			h.shift(2, 0, "S2", 1, false)
			got, known, err := h.env.Reader.LastEvent(context.Background())
			if err != nil || !known || !got.Equal(time.Date(2027, 1, 1, 0, 0, 2, 0, time.UTC)) {
				t.Fatalf("last event = %v, %v, %v", got, known, err)
			}
		}},
		{"kpi-a-higher-version-of-a-shift-replaces-a-lower-one-whatever-the-order", func(t *testing.T, h *kpiHarness) {
			h.apply(kpi.CoverageFact{Site: h.site, Shift: kpiShift(1), Path: "PICK", Required: 5, Published: 5, Version: 1})
			h.shift(1, 0, "S1", 2, true)  // the cancellation arrives first
			h.shift(1, 0, "S1", 1, false) // the older scheduling arrives late and must not revive it
			h.shift(1, 0, "S1", 2, false) // an equal version is not news
			kpiFail(t, "a cancelled shift counts nowhere", h.coverage(h.filter(0, 6)), nil)
		}},
		{"kpi-a-shift-cancelled-then-scheduled-again-at-a-higher-version-stands", func(t *testing.T, h *kpiHarness) {
			h.apply(kpi.CoverageFact{Site: h.site, Shift: kpiShift(1), Path: "PICK", Required: 5, Published: 5, Version: 1})
			h.shift(1, 0, "S1", 2, true)
			h.shift(1, 0, "S1", 3, false)
			kpiFail(t, "coverage", h.coverage(h.filter(0, 6)), []kpi.CoverageRow{{Date: KPIDay, Path: "PICK", Required: 5, Published: 5, Counted: 5}})
		}},
	}
}

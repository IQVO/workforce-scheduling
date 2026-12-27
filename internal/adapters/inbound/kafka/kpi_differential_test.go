package kafka

import (
	"context"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/testing/kpistream"
)

func streamFilter(site string) repository.KPIFilter {
	w, err := kpi.NewWindow(shared.LocalDate{Year: 2027, Month: 1, Day: 1}, shared.LocalDate{Year: 2027, Month: 1, Day: 31})
	if err != nil {
		panic(err)
	}
	return repository.KPIFilter{Site: shared.SiteCode(site), Window: w, AsOf: kpistream.AsOf, Limit: 100000}
}

// reportsOf renders every list of the store for the site in the text the recomputation renders in.
func (h *kpiHarness) reportsOf(t *testing.T, site string) string {
	t.Helper()
	ctx, f := context.Background(), streamFilter(site)
	cov, err := h.store.Coverage(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	stab, err := h.store.Stability(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	adh, err := h.store.Adherence(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	flex, err := h.store.Flex(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	return kpistream.Render(cov, stab, adh, flex)
}

// A recorded stream, shuffled and with redeliveries and types no figure is folded from, is replayed through the real decoder,
// the real use case and the in-memory twin; every report must equal the figures recomputed from the stream alone, the plain way.
func TestAReplayedStreamAnswersWhatARecomputationFromTheStreamAnswers(t *testing.T) {
	for seed := int64(1); seed <= 6; seed++ {
		messages := kpistream.Generate(seed, 80)
		h := newKPIHarness(t)
		h.mustRun(t, messages...)
		if len(h.dlq.written) != 0 {
			t.Fatalf("seed %d: %d messages of the stream were dead-lettered, the stream is valid", seed, len(h.dlq.written))
		}
		for _, site := range []string{kpistream.SiteA, kpistream.SiteB} {
			got, want := h.reportsOf(t, site), kpistream.Expected(site, messages)
			if got != want {
				t.Fatalf("seed %d, site %s: the reports differ from the recomputation\n--- reports\n%s\n--- recomputed\n%s", seed, site, got, want)
			}
			// the stream is large enough to exercise every report, or the comparison proves nothing
			for _, kind := range []string{"coverage ", "stability ", "adherence ", "flex "} {
				if !strings.Contains(want, kind) {
					t.Errorf("seed %d, site %s: the recomputation has no %q row", seed, site, kind)
				}
			}
		}
	}
}

// The same stream in the opposite order and delivered twice over answers the same: the order of arrival and the redeliveries
// change nothing.
func TestTheOrderOfArrivalAndTheRedeliveriesChangeNothing(t *testing.T) {
	messages := kpistream.Generate(11, 60)
	reversed := make([][]byte, len(messages))
	for i, m := range messages {
		reversed[len(messages)-1-i] = m
	}
	a, b := newKPIHarness(t), newKPIHarness(t)
	a.mustRun(t, messages...)
	b.mustRun(t, append(reversed, messages...)...)
	if x, y := a.reportsOf(t, kpistream.SiteA), b.reportsOf(t, kpistream.SiteA); x != y {
		t.Fatalf("the order changed the reports:\n%s\nvs\n%s", x, y)
	}
}

// No report of the stream holds the id of an associate it was made from.
func TestNoReportOfTheStreamHoldsAnAssociateId(t *testing.T) {
	h := newKPIHarness(t)
	h.mustRun(t, kpistream.Generate(3, 60)...)
	for _, site := range []string{kpistream.SiteA, kpistream.SiteB} {
		text := h.reportsOf(t, site)
		for n := 1; n <= kpistream.Associates; n++ {
			if strings.Contains(text, kpistream.AssociateID(n)) {
				t.Errorf("a report holds %s", kpistream.AssociateID(n))
			}
		}
	}
}

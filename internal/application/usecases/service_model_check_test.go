package usecases_test

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

// checkInvariants compares everything the service holds with the model after every step:
// the natural key is unique, the listing is in order and complete, every shift is what the model
// says, a cancelled shift never changes, every pattern has the model's version and status, and the
// events appended are exactly the effective changes.
func (h *modelHarness) checkInvariants(t *rapid.T) {
	h.checkListing(t)
	h.checkShifts(t)
	h.checkPatterns(t)
	if got := len(h.e.store.Appended()); got != h.events {
		t.Fatalf("%d events appended, the model counts %d effective changes", got, h.events)
	}
}

func (h *modelHarness) listAll(t *rapid.T) []views.ShiftView {
	var all []views.ShiftView
	q := usecases.ShiftQuery{Site: "WH1", Limit: 7}
	for {
		page, err := h.e.svc.ListShifts(h.ctx, q)
		if err != nil {
			t.Fatalf("ListShifts: %v", err)
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" {
			return all
		}
		q.Cursor = page.NextCursor
	}
}

func (h *modelHarness) checkListing(t *rapid.T) {
	all := h.listAll(t)
	if len(all) != len(h.shifts) {
		t.Fatalf("listing holds %d shifts, the model %d", len(all), len(h.shifts))
	}
	keys := map[string]bool{}
	for _, v := range all {
		key := v.Date + "|" + v.Code
		if keys[key] {
			t.Fatalf("natural key %s appears twice", key)
		}
		keys[key] = true
	}
	if !slices.IsSortedFunc(all, compareViews) {
		t.Fatalf("listing is out of order: %v", all)
	}
}

func compareViews(a, b views.ShiftView) int {
	ta, _ := time.Parse(time.RFC3339, a.Start)
	tb, _ := time.Parse(time.RFC3339, b.Start)
	if a.Date != b.Date {
		return strings.Compare(a.Date, b.Date)
	}
	if !ta.Equal(tb) {
		return ta.Compare(tb)
	}
	return strings.Compare(a.Id, b.Id)
}

func (h *modelHarness) checkShifts(t *rapid.T) {
	for id, m := range h.shifts {
		v, err := h.e.svc.GetShift(h.ctx, id)
		if err != nil {
			t.Fatalf("GetShift(%s): %v", id, err)
		}
		start, _ := time.Parse(time.RFC3339, v.Start)
		end, _ := time.Parse(time.RFC3339, v.End)
		if !start.Equal(m.start) || !end.Equal(m.end) || v.Version != m.version || (v.Status == "CANCELLED") != m.cancelled || v.Date != m.date.String() || v.Code != m.code {
			t.Fatalf("shift %s is %+v, the model has %+v", id, v, m)
		}
		if frozen, ok := h.frozen[id]; ok && fmt.Sprintf("%+v", frozen) != fmt.Sprintf("%+v", v) {
			t.Fatalf("cancelled shift %s changed:\n%+v\n%+v", id, frozen, v)
		}
	}
}

func (h *modelHarness) checkPatterns(t *rapid.T) {
	for code, m := range h.patterns {
		v, err := h.e.svc.GetPattern(h.ctx, "WH1", code)
		if err != nil {
			t.Fatalf("GetPattern(%s): %v", code, err)
		}
		if v.Version != m.version || (v.Status == "RETIRED") != m.retired {
			t.Fatalf("pattern %s is %+v, the model has %+v", code, v, m)
		}
	}
}

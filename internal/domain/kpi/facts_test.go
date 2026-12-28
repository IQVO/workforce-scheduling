package kpi_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const shiftID = shared.ScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-1234567890ab")

var day = shared.LocalDate{Year: 2027, Month: 1, Day: 4}

func TestNewerKeepsOnlyAHigherVersion(t *testing.T) {
	for name, c := range map[string]struct {
		held, incoming int64
		want           bool
	}{
		"higher": {3, 4, true}, "equal": {3, 3, false}, "lower": {3, 2, false}, "first": {0, 1, true},
	} {
		if got := kpi.Newer(c.held, c.incoming); got != c.want {
			t.Errorf("%s: Newer(%d, %d) = %v, want %v", name, c.held, c.incoming, got, c.want)
		}
	}
}

func TestAnAssociateRefIsStableOpaqueAndDistinct(t *testing.T) {
	a, b := kpi.AssociateRef("A-1"), kpi.AssociateRef("A-2")
	if a == b {
		t.Fatal("two associates share a reference")
	}
	if a != kpi.AssociateRef("A-1") {
		t.Fatal("the reference of one associate is not stable")
	}
	if len(a) != 32 || strings.Contains(a, "A-1") {
		t.Fatalf("reference %q: want 32 hex digits that do not hold the id", a)
	}
	if kpi.AssociateRef("A-1") == kpi.AssociateRef("a-1") {
		t.Error("ids are compared byte for byte")
	}
}

func TestFactsAreValidatedAtTheEdge(t *testing.T) {
	ok := map[string]kpi.Fact{
		"shift":        kpi.ShiftFact{Shift: shiftID, Site: "WH1", Date: day, Code: "S1", Version: 1},
		"coverage":     kpi.CoverageFact{Site: "WH1", Shift: shiftID, Path: "PICK", Required: 5, Published: 3, Version: 2},
		"assignment":   kpi.AssignmentFact{Site: "WH1", Shift: shiftID, Associate: "A-1", Present: true, Start: time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC), End: time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC).Add(8 * time.Hour), Version: 4},
		"gap":          kpi.GapFact{Site: "WH1", Shift: shiftID, Path: "PICK", Gap: 3, Version: 2},
		"a closed gap": kpi.GapFact{Site: "WH1", Shift: shiftID, Path: "PICK", Version: 1},
		"miss":         kpi.MissFact{Site: "WH1", Shift: shiftID, Associate: "A-1", Outcome: kpi.OutcomeNoShow, Version: 5},
		"offer":        kpi.OfferFact{Site: "WH1", Offer: "o-1", Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Offered: 3, Accepted: 1, Version: 2},
		// the edges of every rule are good: zero heads, a full offer, the longest id, the first version
		"coverage at zero":    kpi.CoverageFact{Site: "WH1", Shift: shiftID, Path: "PICK", Version: 1},
		"a full offer":        kpi.OfferFact{Site: "WH1", Offer: "o-1", Shift: shiftID, Path: "PICK", Kind: kpi.KindVTO, Offered: 1, Accepted: 1, Closed: true, Reason: "FILLED", Version: 1},
		"the longest id":      kpi.OfferFact{Site: "WH1", Offer: strings.Repeat("o", 64), Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Offered: 2, Version: 1},
		"a reason of its own": kpi.OfferFact{Site: "WH1", Offer: "o-1", Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Offered: 2, Accepted: 1, Closed: true, Reason: "SOMETHING_NEW", Version: 4},
		"a no show":           kpi.MissFact{Site: "WH1", Shift: shiftID, Associate: "A-1", Outcome: kpi.OutcomeLate, Version: 1},
	}
	for name, f := range ok {
		if err := f.Validate(); err != nil {
			t.Errorf("%s: a good fact is refused: %v", name, err)
		}
	}
	bad := map[string]kpi.Fact{
		"gap of nobody's site":           kpi.GapFact{Shift: shiftID, Path: "PICK", Version: 1},
		"gap with no path":               kpi.GapFact{Site: "WH1", Shift: shiftID, Version: 1},
		"a negative gap":                 kpi.GapFact{Site: "WH1", Shift: shiftID, Path: "PICK", Gap: -1, Version: 1},
		"gap at version 0":               kpi.GapFact{Site: "WH1", Shift: shiftID, Path: "PICK"},
		"shift without a site":           kpi.ShiftFact{Shift: shiftID, Date: day, Code: "S1", Version: 1},
		"shift with a bad id":            kpi.ShiftFact{Shift: "x", Site: "WH1", Date: day, Code: "S1", Version: 1},
		"shift with no date":             kpi.ShiftFact{Shift: shiftID, Site: "WH1", Code: "S1", Version: 1},
		"shift with no code":             kpi.ShiftFact{Shift: shiftID, Site: "WH1", Date: day, Version: 1},
		"shift at version 0":             kpi.ShiftFact{Shift: shiftID, Site: "WH1", Date: day, Code: "S1"},
		"coverage with a negative need":  kpi.CoverageFact{Site: "WH1", Shift: shiftID, Path: "PICK", Required: -1, Version: 1},
		"coverage with negative heads":   kpi.CoverageFact{Site: "WH1", Shift: shiftID, Path: "PICK", Published: -1, Version: 1},
		"coverage with no path":          kpi.CoverageFact{Site: "WH1", Shift: shiftID, Required: 1, Version: 1},
		"coverage at version 0":          kpi.CoverageFact{Site: "WH1", Shift: shiftID, Path: "PICK", Required: 1},
		"assignment with no start":       kpi.AssignmentFact{Site: "WH1", Shift: shiftID, Associate: "A-1", Present: true, Version: 1},
		"assignment of nobody":           kpi.AssignmentFact{Site: "WH1", Shift: shiftID, Present: true, Version: 1},
		"assignment at version 0":        kpi.AssignmentFact{Site: "WH1", Shift: shiftID, Associate: "A-1", Present: true},
		"miss with another outcome":      kpi.MissFact{Site: "WH1", Shift: shiftID, Associate: "A-1", Outcome: "early_leave", Version: 1},
		"miss of nobody":                 kpi.MissFact{Site: "WH1", Shift: shiftID, Outcome: kpi.OutcomeLate, Version: 1},
		"offer of another kind":          kpi.OfferFact{Site: "WH1", Offer: "o-1", Shift: shiftID, Path: "PICK", Kind: "SWAP", Offered: 1, Version: 1},
		"offer with no id":               kpi.OfferFact{Site: "WH1", Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Offered: 1, Version: 1},
		"offer taking more than offered": kpi.OfferFact{Site: "WH1", Offer: "o-1", Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Offered: 1, Accepted: 2, Version: 1},
		"offer of an id too long":        kpi.OfferFact{Site: "WH1", Offer: strings.Repeat("o", 65), Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Offered: 1, Version: 1},
		"offer of a blank id":            kpi.OfferFact{Site: "WH1", Offer: "  ", Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Offered: 1, Version: 1},
		"offer with no path":             kpi.OfferFact{Site: "WH1", Offer: "o-1", Shift: shiftID, Kind: kpi.KindVET, Offered: 1, Version: 1},
		"offer with no site":             kpi.OfferFact{Offer: "o-1", Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Offered: 1, Version: 1},
		"miss with no site":              kpi.MissFact{Shift: shiftID, Associate: "A-1", Outcome: kpi.OutcomeLate, Version: 1},
		"miss at version 0":              kpi.MissFact{Site: "WH1", Shift: shiftID, Associate: "A-1", Outcome: kpi.OutcomeLate},
		"assignment with no site":        kpi.AssignmentFact{Shift: shiftID, Associate: "A-1", Version: 1},
		"coverage with no site":          kpi.CoverageFact{Shift: shiftID, Path: "PICK", Version: 1},
		"offer of no heads":              kpi.OfferFact{Site: "WH1", Offer: "o-1", Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Version: 1},
		"offer taking negative heads":    kpi.OfferFact{Site: "WH1", Offer: "o-1", Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Offered: 1, Accepted: -1, Version: 1},
		"closed with no reason":          kpi.OfferFact{Site: "WH1", Offer: "o-1", Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Offered: 1, Closed: true, Version: 1},
		"open with a reason":             kpi.OfferFact{Site: "WH1", Offer: "o-1", Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Offered: 1, Reason: "FILLED", Version: 1},
	}
	for name, f := range bad {
		if err := f.Validate(); !errors.Is(err, kpi.ErrInvalidFact) {
			t.Errorf("%s: Validate = %v, want ErrInvalidFact", name, err)
		}
	}
}

func TestAnOfferIsFilledOnlyByTheReasonFilled(t *testing.T) {
	o := kpi.OfferFact{Site: "WH1", Offer: "o-1", Shift: shiftID, Path: "PICK", Kind: kpi.KindVET, Offered: 2, Accepted: 2, Closed: true, Reason: "FILLED", Version: 3}
	if !o.Filled() {
		t.Error("an offer closed FILLED is filled")
	}
	o.Reason = "GAP_CLOSED"
	if o.Filled() {
		t.Error("an offer closed for another reason is not filled, whatever its heads")
	}
	o.Closed, o.Reason = false, ""
	if o.Filled() {
		t.Error("an open offer is not filled")
	}
}

func TestAnAssignmentAddedOrRemovedLateIsALateChange(t *testing.T) {
	a := kpi.AssignmentFact{Site: "WH1", Shift: shiftID, Associate: "A-1", Present: true, Late: true, Version: 2}
	kind, late := a.LateChange()
	if !late || kind != kpi.LateAdded {
		t.Errorf("late add = %q, %v", kind, late)
	}
	a.Present = false
	kind, late = a.LateChange()
	if !late || kind != kpi.LateRemoved {
		t.Errorf("late removal = %q, %v", kind, late)
	}
	a.Late = false
	if _, late = a.LateChange(); late {
		t.Error("a change inside no notice window is not a late change")
	}
}

func TestAWindowIsBoundedAndOrdered(t *testing.T) {
	from := shared.LocalDate{Year: 2027, Month: 1, Day: 1}
	for name, c := range map[string]struct {
		to   shared.LocalDate
		days int
		ok   bool
	}{
		"one day":          {from, 1, true},
		"a week":           {from.AddDays(6), 7, true},
		"the longest":      {from.AddDays(kpi.MaxWindowDays - 1), kpi.MaxWindowDays, true},
		"one day too long": {from.AddDays(kpi.MaxWindowDays), 0, false},
		"backwards":        {from.AddDays(-1), 0, false},
	} {
		w, err := kpi.NewWindow(from, c.to)
		if c.ok != (err == nil) || (err != nil && !errors.Is(err, kpi.ErrInvalidWindow)) {
			t.Errorf("%s: NewWindow err = %v, want ok=%v", name, err, c.ok)
			continue
		}
		if c.ok && w.Days() != c.days {
			t.Errorf("%s: Days = %d, want %d", name, w.Days(), c.days)
		}
	}
	if _, err := kpi.NewWindow(shared.LocalDate{}, from); !errors.Is(err, kpi.ErrInvalidWindow) {
		t.Errorf("a window with no start: %v", err)
	}
	if _, err := kpi.NewWindow(from, shared.LocalDate{}); !errors.Is(err, kpi.ErrInvalidWindow) {
		t.Errorf("a window with no end: %v", err)
	}
}

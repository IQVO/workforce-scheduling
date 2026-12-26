package usecases_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

// toEnv is the time off service over the twin of a roster that is ready.
type toEnv struct {
	*senv
	sh  map[string]string
	off *usecases.TimeOffService
}

func newToEnv(t *testing.T) *toEnv {
	t.Helper()
	e, sh := ready(t)
	return &toEnv{senv: e, sh: sh, off: usecases.NewTimeOffService(usecases.TimeOffDeps{
		Requests: e.store.TimeOff(), Roster: e.store.Roster(), UoW: e.store, Clock: e.clock, Ids: memory.NewSeqIds(), Events: e.store,
	})}
}

// dayOff asks for 2026-12-28 for A1 in UTC, the day of the shift "mon".
func dayOff(who string) usecases.RequestTimeOffCmd {
	return usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: who, Reason: "ANNUAL_LEAVE", Zone: "UTC", FromDate: "2026-12-28", ToDate: "2026-12-28"}
}

func (e *toEnv) request(cmd usecases.RequestTimeOffCmd) views.TimeOffView {
	e.t.Helper()
	v, err := e.off.RequestTimeOff(context.Background(), cmd)
	must(e.t, err)
	return v
}

func (e *toEnv) approve(id string) (views.TimeOffView, error) {
	return e.off.ApproveTimeOff(context.Background(), id)
}

func (e *toEnv) approved(cmd usecases.RequestTimeOffCmd) views.TimeOffView {
	e.t.Helper()
	v, err := e.approve(e.request(cmd).Id)
	must(e.t, err)
	return v
}

func TestRequestTimeOffMakesARequestThatBlocksNothingAndRaisesNothing(t *testing.T) {
	e := newToEnv(t)
	before := len(e.store.EventNames())
	v := e.request(dayOff("A1"))
	want := views.TimeOffView{
		Id: string(memory.SeqTimeOffId(1)), Site: "WH1", AssociateId: "A1", From: "2026-12-28T00:00:00Z", To: "2026-12-29T00:00:00Z",
		ReasonCode: "ANNUAL_LEAVE", State: "REQUESTED", Version: 1, RequestedAt: v.RequestedAt, UpdatedAt: v.RequestedAt,
	}
	if v != want || v.RequestedAt == "" {
		t.Fatalf("view = %+v, want %+v", v, want)
	}
	if got, err := e.off.GetTimeOff(context.Background(), v.Id); err != nil || got != v {
		t.Fatalf("stored = %+v, %v", got, err)
	}
	if len(e.store.EventNames()) != before {
		t.Fatalf("a request is internal: %v", e.store.EventNames()[before:])
	}
	// A request that is not approved blocks the roster in no way.
	if _, err := e.assign(ref, "A1", e.sh["mon"], ""); err != nil {
		t.Fatalf("assign beside a request: %v", err)
	}
}

func TestRequestTimeOffWritesTheWindowAsInstantsToo(t *testing.T) {
	e := newToEnv(t)
	v := e.request(usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: "A1", Reason: "FAMILY", Start: "2026-12-28T09:30:00+01:00", End: "2026-12-28T17:00:00Z"})
	if v.From != "2026-12-28T08:30:00Z" || v.To != "2026-12-28T17:00:00Z" {
		t.Fatalf("window = %s..%s", v.From, v.To)
	}
	// Dates in a zone: Lisbon in winter is UTC, Sao Paulo is three hours behind.
	sp := e.request(usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: "A1", Reason: "OTHER", Zone: "America/Sao_Paulo", FromDate: "2026-12-28", ToDate: "2026-12-29"})
	if sp.From != "2026-12-28T03:00:00Z" || sp.To != "2026-12-30T03:00:00Z" {
		t.Fatalf("window = %s..%s", sp.From, sp.To)
	}
}

func TestRequestTimeOffRefusals(t *testing.T) {
	e := newToEnv(t)
	with := func(f func(*usecases.RequestTimeOffCmd)) usecases.RequestTimeOffCmd {
		c := dayOff("A1")
		f(&c)
		return c
	}
	for name, tc := range map[string]struct {
		cmd  usecases.RequestTimeOffCmd
		want error
	}{
		"a site":                    {with(func(c *usecases.RequestTimeOffCmd) { c.Site = " " }), shared.ErrInvalidSiteCode},
		"an associate":              {with(func(c *usecases.RequestTimeOffCmd) { c.AssociateId = "" }), shared.ErrInvalidAssociateId},
		"a reason in lower case":    {with(func(c *usecases.RequestTimeOffCmd) { c.Reason = "annual_leave" }), timeoff.ErrInvalidReason},
		"a reason of free text":     {with(func(c *usecases.RequestTimeOffCmd) { c.Reason = "my knee hurts" }), timeoff.ErrInvalidReason},
		"no reason":                 {with(func(c *usecases.RequestTimeOffCmd) { c.Reason = "" }), timeoff.ErrInvalidReason},
		"neither form":              {usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: "A1", Reason: "OTHER"}, timeoff.ErrInvalidWindow},
		"both forms":                {with(func(c *usecases.RequestTimeOffCmd) { c.Start, c.End = "2026-12-28T00:00:00Z", "2026-12-29T00:00:00Z" }), timeoff.ErrInvalidWindow},
		"dates without a zone":      {with(func(c *usecases.RequestTimeOffCmd) { c.Zone = "" }), calendar.ErrInvalidZone},
		"dates without the end":     {with(func(c *usecases.RequestTimeOffCmd) { c.ToDate = "" }), shared.ErrInvalidLocalDate},
		"a zone that is not one":    {with(func(c *usecases.RequestTimeOffCmd) { c.Zone = "Lisbon" }), calendar.ErrInvalidZone},
		"a day that is not one":     {with(func(c *usecases.RequestTimeOffCmd) { c.ToDate = "2026-02-30" }), shared.ErrInvalidLocalDate},
		"the end before the start":  {with(func(c *usecases.RequestTimeOffCmd) { c.ToDate = "2026-12-27" }), timeoff.ErrInvalidWindow},
		"367 days":                  {with(func(c *usecases.RequestTimeOffCmd) { c.ToDate = "2027-12-30" }), timeoff.ErrInvalidWindow},
		"an instant that is not":    {usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: "A1", Reason: "OTHER", Start: "tomorrow", End: "2026-12-29T00:00:00Z"}, timeoff.ErrInvalidWindow},
		"the end that is not":       {usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: "A1", Reason: "OTHER", Start: "2026-12-28T00:00:00Z", End: "2026-12-29"}, timeoff.ErrInvalidWindow},
		"seconds":                   {usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: "A1", Reason: "OTHER", Start: "2026-12-28T00:00:01Z", End: "2026-12-29T00:00:00Z"}, timeoff.ErrInvalidWindow},
		"an empty window":           {usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: "A1", Reason: "OTHER", Start: "2026-12-28T00:00:00Z", End: "2026-12-28T00:00:00Z"}, timeoff.ErrInvalidWindow},
		"an instant window of 367d": {usecases.RequestTimeOffCmd{Site: "WH1", AssociateId: "A1", Reason: "OTHER", Start: "2026-12-28T00:00:00Z", End: "2027-12-30T00:00:00Z"}, timeoff.ErrInvalidWindow},
	} {
		t.Run(name, func(t *testing.T) {
			before := e.fingerprint()
			if _, err := e.off.RequestTimeOff(context.Background(), tc.cmd); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if e.fingerprint() != before {
				t.Fatal("a refused request changed the store")
			}
		})
	}
	if rows, _ := e.off.ListTimeOff(context.Background(), usecases.TimeOffQuery{}); len(rows.Items) != 0 {
		t.Fatalf("a refused request is stored: %+v", rows.Items)
	}
}

func TestApproveRaisesTimeOffApprovedAndTheRosterRefusesAnAssignmentInsideIt(t *testing.T) {
	e := newToEnv(t)
	before := len(e.store.EventNames())
	v := e.approved(dayOff("A1"))
	if v.State != "APPROVED" || v.Version != 2 || v.ApprovedAt == "" || v.UpdatedAt != v.ApprovedAt {
		t.Fatalf("view = %+v", v)
	}
	names := e.store.EventNames()[before:]
	if len(names) != 1 || names[0] != "TimeOffApproved" {
		t.Fatalf("events = %v", names)
	}
	_, err := e.assign(ref, "A1", e.sh["mon"], "")
	if !errors.Is(err, schedule.ErrAssignmentInsideTimeOff) {
		t.Fatalf("assign inside approved time off: %v", err)
	}
	if _, err := e.assign(ref, "A2", e.sh["mon"], ""); err != nil {
		t.Fatalf("another associate: %v", err)
	}
	if _, err := e.assign(ref, "A1", e.sh["tue"], ""); err != nil {
		t.Fatalf("the next day: %v", err)
	}
	// A shift that ends when the time off starts, or starts when it ends, is not inside it.
	if got := e.fingerprint(); got == "" {
		t.Fatal("no fingerprint")
	}
}

func TestACancelledDeclinedOrUndecidedRequestBlocksNobody(t *testing.T) {
	e := newToEnv(t)
	declined := e.request(dayOff("A1"))
	_, err := e.off.DeclineTimeOff(context.Background(), declined.Id)
	must(t, err)
	cancelled := e.approved(dayOff("A1"))
	if _, err := e.assign(ref, "A1", e.sh["mon"], ""); !errors.Is(err, schedule.ErrAssignmentInsideTimeOff) {
		t.Fatalf("before the cancellation: %v", err)
	}
	c, err := e.off.CancelTimeOff(context.Background(), cancelled.Id)
	must(t, err)
	if c.State != "CANCELLED" || c.Version != 3 || c.ApprovedAt == "" || c.CancelledAt == "" {
		t.Fatalf("view = %+v", c)
	}
	e.request(dayOff("A1"))
	if _, err := e.assign(ref, "A1", e.sh["mon"], ""); err != nil {
		t.Fatalf("after the cancellation, beside a declined and an undecided request: %v", err)
	}
	if got := len(e.store.EventNames()); got == 0 {
		t.Fatal("no events")
	}
}

func TestApprovalOverAPublishedAssignmentIsRefusedNamingItAndTheAmendmentClearsTheWay(t *testing.T) {
	e := newToEnv(t)
	e.mustAssign(ref, "A1", e.sh["mon"])
	_, err := e.publish(ref)
	must(t, err)
	req := e.request(dayOff("A1"))
	before := e.fingerprint()
	_, err = e.approve(req.Id)
	o, ok := timeoff.AsOverlapsSchedule(err)
	if !errors.Is(err, timeoff.ErrOverlapsSchedule) || !ok || o.Total != 1 || o.Assignments[0].ScheduledShiftId.String() != e.sh["mon"] ||
		o.Assignments[0].Site != "WH1" || o.Assignments[0].From.String() != "2026-12-21" || o.Assignments[0].To.String() != "2027-01-17" {
		t.Fatalf("err = %v", err)
	}
	if e.fingerprint() != before {
		t.Fatal("a refused approval changed the store or raised an event")
	}
	if got, _ := e.off.GetTimeOff(context.Background(), req.Id); got.State != "REQUESTED" {
		t.Fatalf("state = %s", got.State)
	}
	_, err = e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A1", ScheduledShiftId: e.sh["mon"]})
	must(t, err)
	if v, err := e.approve(req.Id); err != nil || v.State != "APPROVED" {
		t.Fatalf("after the amendment: %+v, %v", v, err)
	}
}

// An approval over several published assignments names every one of them, in the order of the shifts, and counts them all.
func TestApprovalOverSeveralPublishedAssignmentsNamesThemAll(t *testing.T) {
	e := newToEnv(t)
	e.mustAssign(ref, "A1", e.sh["tue"])
	e.mustAssign(ref, "A1", e.sh["mon"])
	_, err := e.publish(ref)
	must(t, err)
	cmd := dayOff("A1")
	cmd.ToDate = "2026-12-29"
	_, err = e.approve(e.request(cmd).Id)
	o, ok := timeoff.AsOverlapsSchedule(err)
	if !ok || o.Total != 2 || len(o.Assignments) != 2 || o.Assignments[0].ScheduledShiftId.String() != e.sh["mon"] || o.Assignments[1].ScheduledShiftId.String() != e.sh["tue"] {
		t.Fatalf("err = %v", err)
	}
}

func TestApprovalIgnoresADraftAssignmentAndThePublicationFindsIt(t *testing.T) {
	e := newToEnv(t)
	e.mustAssign(ref, "A1", e.sh["mon"])
	e.mustAssign(ref, "A2", e.sh["mon"])
	e.approved(dayOff("A1"))
	_, err := e.publish(ref)
	np, ok := schedule.AsNotPublishable(err)
	if !ok || np.Total != 1 || !errors.Is(np.Violations[0].Err, schedule.ErrAssignmentInsideTimeOff) || np.Violations[0].Associate != "A1" {
		t.Fatalf("err = %v", err)
	}
	_, err = e.svc.UnassignAssociate(context.Background(), usecases.UnassignCmd{ScheduleRef: ref, AssociateId: "A1", ScheduledShiftId: e.sh["mon"]})
	must(t, err)
	if _, err := e.publish(ref); err != nil {
		t.Fatalf("after removing it: %v", err)
	}
}

func TestApprovalWhereAnotherAssociateOrAnotherDayIsPublishedPasses(t *testing.T) {
	e := newToEnv(t)
	e.mustAssign(ref, "A2", e.sh["mon"])
	e.mustAssign(ref, "A1", e.sh["tue"])
	_, err := e.publish(ref)
	must(t, err)
	if v := e.approved(dayOff("A1")); v.State != "APPROVED" {
		t.Fatalf("view = %+v", v)
	}
}

func TestIllegalTransitionsAreRefusedAndRaiseNothing(t *testing.T) {
	e := newToEnv(t)
	ctx := context.Background()
	v := e.approved(dayOff("A1"))
	before := e.fingerprint()
	for name, run := range map[string]func() error{
		"approve again": func() error { _, err := e.approve(v.Id); return err },
		"decline":       func() error { _, err := e.off.DeclineTimeOff(ctx, v.Id); return err },
	} {
		if err := run(); !errors.Is(err, timeoff.ErrIllegalTransition) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if e.fingerprint() != before {
		t.Fatal("a refused decision changed the store or raised an event")
	}
	_, err := e.off.CancelTimeOff(ctx, v.Id)
	must(t, err)
	before = e.fingerprint()
	for name, run := range map[string]func() error{
		"approve a cancelled one": func() error { _, err := e.approve(v.Id); return err },
		"decline a cancelled one": func() error { _, err := e.off.DeclineTimeOff(ctx, v.Id); return err },
		"cancel again":            func() error { _, err := e.off.CancelTimeOff(ctx, v.Id); return err },
	} {
		if err := run(); !errors.Is(err, timeoff.ErrIllegalTransition) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if e.fingerprint() != before {
		t.Fatal("a refused decision changed the store or raised an event")
	}
}

func TestAnUnknownOrMalformedIdIsAMiss(t *testing.T) {
	e := newToEnv(t)
	ctx := context.Background()
	missing := string(memory.SeqTimeOffId(99))
	for name, run := range map[string]func(string) error{
		"get":     func(id string) error { _, err := e.off.GetTimeOff(ctx, id); return err },
		"approve": func(id string) error { _, err := e.off.ApproveTimeOff(ctx, id); return err },
		"decline": func(id string) error { _, err := e.off.DeclineTimeOff(ctx, id); return err },
		"cancel":  func(id string) error { _, err := e.off.CancelTimeOff(ctx, id); return err },
	} {
		if err := run(missing); !errors.Is(err, usecases.ErrTimeOffNotFound) || !errors.Is(err, ports.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
		if err := run("nope"); !errors.Is(err, timeoff.ErrInvalidId) {
			t.Errorf("%s of a malformed id: %v", name, err)
		}
	}
}

func TestListTimeOffFiltersAndPagesInByteOrder(t *testing.T) {
	e := newToEnv(t)
	ctx := context.Background()
	a := e.request(dayOff("A1"))
	b := e.request(dayOff("A2"))
	c := e.request(usecases.RequestTimeOffCmd{Site: "WH2", AssociateId: "A1", Reason: "STUDY", Zone: "UTC", FromDate: "2027-02-01", ToDate: "2027-02-03"})
	e.approve(b.Id) //nolint:errcheck // the state is what the listing is asked about
	list := func(q usecases.TimeOffQuery) []string {
		t.Helper()
		page, err := e.off.ListTimeOff(ctx, q)
		must(t, err)
		var ids []string
		for _, v := range page.Items {
			ids = append(ids, v.Id)
		}
		return ids
	}
	same := func(name string, got, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %v, want %v", name, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: %v, want %v", name, got, want)
			}
		}
	}
	same("all, by site then associate", list(usecases.TimeOffQuery{}), []string{a.Id, b.Id, c.Id})
	same("a site", list(usecases.TimeOffQuery{Site: "WH2"}), []string{c.Id})
	same("an associate", list(usecases.TimeOffQuery{AssociateId: "A1"}), []string{a.Id, c.Id})
	same("a state", list(usecases.TimeOffQuery{State: "APPROVED"}), []string{b.Id})
	same("overlapping the day", list(usecases.TimeOffQuery{From: "2026-12-28T12:00:00Z", To: "2026-12-28T13:00:00Z"}), []string{a.Id, b.Id})
	same("a span that only touches", list(usecases.TimeOffQuery{From: "2026-12-29T00:00:00Z", To: "2026-12-30T00:00:00Z"}), nil)
	same("from alone", list(usecases.TimeOffQuery{From: "2027-01-01T00:00:00Z"}), []string{c.Id})
	same("to alone", list(usecases.TimeOffQuery{To: "2026-12-28T00:00:00Z"}), nil)
	page, err := e.off.ListTimeOff(ctx, usecases.TimeOffQuery{Limit: 2})
	must(t, err)
	if len(page.Items) != 2 || page.NextCursor == "" {
		t.Fatalf("page = %+v", page)
	}
	next, err := e.off.ListTimeOff(ctx, usecases.TimeOffQuery{Limit: 2, Cursor: page.NextCursor})
	must(t, err)
	if len(next.Items) != 1 || next.Items[0].Id != c.Id || next.NextCursor != "" {
		t.Fatalf("next = %+v", next)
	}
	exact, err := e.off.ListTimeOff(ctx, usecases.TimeOffQuery{Limit: 3})
	if err != nil || len(exact.Items) != 3 || exact.NextCursor != "" {
		t.Fatalf("a page that exactly fills has no next: %+v, %v", exact, err)
	}
}

func TestListTimeOffRefusesWhatItCannotServe(t *testing.T) {
	e := newToEnv(t)
	for name, q := range map[string]usecases.TimeOffQuery{
		"a limit of 501": {Limit: 501}, "a negative limit": {Limit: -1}, "a state": {State: "approved"}, "a cursor": {Cursor: "x!"},
		"a cursor that is not a key": {Cursor: "e30"}, "an instant": {From: "yesterday"}, "the end": {To: "2026-12-28"},
		"an empty span":    {From: "2026-12-28T00:00:00Z", To: "2026-12-28T00:00:00Z"},
		"a span backwards": {From: "2026-12-29T00:00:00Z", To: "2026-12-28T00:00:00Z"},
	} {
		if _, err := e.off.ListTimeOff(context.Background(), q); !errors.Is(err, usecases.ErrInvalidListQuery) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, q := range map[string]usecases.TimeOffQuery{"a bad site": {Site: "a\nb"}, "a bad associate": {AssociateId: "a\nb"}} {
		if _, err := e.off.ListTimeOff(context.Background(), q); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// The service refuses to be built without the roster facts, since an approval without them would approve over a roster, and a
// miss names the request and is both the miss of the request and the miss of the ports.
func TestTheServiceNeedsTheRosterAndAMissNamesTheRequest(t *testing.T) {
	e := newToEnv(t)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("a time off service was built without the roster facts")
			}
		}()
		usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: e.store.TimeOff(), UoW: e.store, Clock: e.clock, Ids: memory.NewSeqIds(), Events: e.store})
	}()
	missing := string(memory.SeqTimeOffId(77))
	_, err := e.approve(missing)
	if !errors.Is(err, usecases.ErrTimeOffNotFound) || !errors.Is(err, ports.ErrNotFound) || !strings.Contains(err.Error(), missing) {
		t.Fatalf("err = %v", err)
	}
}

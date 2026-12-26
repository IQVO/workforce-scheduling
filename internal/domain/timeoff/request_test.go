package timeoff_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

func TestSubmit(t *testing.T) {
	r, err := timeoff.Submit(id1, "WH1", "assoc-1", week(t), timeoff.ReasonFamily, t0)
	if err != nil {
		t.Fatal(err)
	}
	if r.Id() != id1 || r.Site() != "WH1" || r.Associate() != "assoc-1" || r.Reason() != timeoff.ReasonFamily {
		t.Fatalf("request = %+v", r.Snapshot())
	}
	if r.Window() != week(t) || r.State() != timeoff.StateRequested || r.Version() != 1 || !r.RequestedAt().Equal(t0) || !r.UpdatedAt().Equal(t0) || r.Blocks() {
		t.Fatalf("request = %+v", r.Snapshot())
	}
	assertUndecided(t, r)
}

func assertUndecided(t *testing.T, r *timeoff.Request) {
	t.Helper()
	if !r.ApprovedAt().IsZero() || !r.DeclinedAt().IsZero() || !r.CancelledAt().IsZero() || len(r.PullEvents()) != 0 {
		t.Fatalf("a request that was not decided has no decision stamp and raises nothing: %+v", r.Snapshot())
	}
}

func TestTheShortestWindowIsOneMinuteAndTheLongestIsTheBoundOfTheAggregate(t *testing.T) {
	start := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	for name, w := range map[string]timeoff.Window{
		"one minute":       {Start: start, End: start.Add(time.Minute)},
		"the longest":      {Start: start, End: start.Add(time.Duration(timeoff.MaxElapsedMinutes) * time.Minute)},
		"the exact day":    {Start: start, End: start.Add(24 * time.Hour)},
		"in the last year": {Start: time.Date(2100, 12, 30, 0, 0, 0, 0, time.UTC), End: time.Date(2100, 12, 31, 0, 0, 0, 0, time.UTC)},
	} {
		if _, err := timeoff.Submit(id1, "WH1", "a", w, timeoff.ReasonOther, t0); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, w := range map[string]timeoff.Window{
		"empty":       {Start: start, End: start},
		"backwards":   {Start: start, End: start.Add(-time.Minute)},
		"before 2000": {Start: time.Date(1999, 12, 31, 0, 0, 0, 0, time.UTC), End: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)},
		"after 2100":  {Start: time.Date(2100, 12, 31, 0, 0, 0, 0, time.UTC), End: time.Date(2101, 1, 1, 0, 0, 0, 0, time.UTC)},
	} {
		if _, err := timeoff.Submit(id1, "WH1", "a", w, timeoff.ReasonOther, t0); !errors.Is(err, timeoff.ErrInvalidWindow) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSubmitRefuses(t *testing.T) {
	tests := []struct {
		name string
		call func() error
		want error
	}{
		{"id", func() error { _, e := timeoff.Submit("x", "WH1", "a", week(t), timeoff.ReasonOther, t0); return e }, timeoff.ErrInvalidId},
		{"id in upper case", func() error {
			_, e := timeoff.Submit("0194F5A0-7C3E-7A11-8B22-3C4D5E6F7A81", "WH1", "a", week(t), timeoff.ReasonOther, t0)
			return e
		}, timeoff.ErrInvalidId},
		{"site", func() error { _, e := timeoff.Submit(id1, " WH1", "a", week(t), timeoff.ReasonOther, t0); return e }, shared.ErrInvalidSiteCode},
		{"associate", func() error { _, e := timeoff.Submit(id1, "WH1", "", week(t), timeoff.ReasonOther, t0); return e }, shared.ErrInvalidAssociateId},
		{"window", func() error {
			_, e := timeoff.Submit(id1, "WH1", "a", timeoff.Window{}, timeoff.ReasonOther, t0)
			return e
		}, timeoff.ErrInvalidWindow},
		{"window with seconds", func() error {
			w := timeoff.Window{Start: week(t).Start.Add(time.Second), End: week(t).End}
			_, e := timeoff.Submit(id1, "WH1", "a", w, timeoff.ReasonOther, t0)
			return e
		}, timeoff.ErrInvalidWindow},
		{"window over the bound", func() error {
			w := timeoff.Window{Start: week(t).Start, End: week(t).Start.Add(time.Duration(timeoff.MaxElapsedMinutes+1) * time.Minute)}
			_, e := timeoff.Submit(id1, "WH1", "a", w, timeoff.ReasonOther, t0)
			return e
		}, timeoff.ErrInvalidWindow},
		{"reason", func() error { _, e := timeoff.Submit(id1, "WH1", "a", week(t), "SICK", t0); return e }, timeoff.ErrInvalidReason},
		{"reason of no code", func() error { _, e := timeoff.Submit(id1, "WH1", "a", week(t), "", t0); return e }, timeoff.ErrInvalidReason},
		{"instant", func() error {
			_, e := timeoff.Submit(id1, "WH1", "a", week(t), timeoff.ReasonOther, time.Time{})
			return e
		}, timeoff.ErrInvalidInstant},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestReasonsAreAClosedList(t *testing.T) {
	want := []string{"ANNUAL_LEAVE", "PERSONAL", "FAMILY", "PUBLIC_DUTY", "STUDY", "UNPAID", "OTHER"}
	got := timeoff.Reasons()
	if len(got) != len(want) {
		t.Fatalf("reasons = %v", got)
	}
	for i, r := range got {
		if r.String() != want[i] || !r.Valid() {
			t.Errorf("reason %d = %q", i, r)
		}
		if p, err := timeoff.ParseReason(want[i]); err != nil || p != r {
			t.Errorf("parse %q = %q, %v", want[i], p, err)
		}
	}
	for _, bad := range []string{"", "annual_leave", " OTHER", "OTHER ", "SICK", "HOLIDAY", "OTHER\n", "A very long free text about a medical thing"} {
		if _, err := timeoff.ParseReason(bad); !errors.Is(err, timeoff.ErrInvalidReason) {
			t.Errorf("%q parsed: %v", bad, err)
		}
		if timeoff.Reason(bad).Valid() {
			t.Errorf("%q is valid", bad)
		}
	}
}

type decision struct {
	to  timeoff.State
	run func(*timeoff.Request, time.Time) error
}

var decisions = []decision{
	{timeoff.StateApproved, func(r *timeoff.Request, at time.Time) error { return r.Approve(timeoff.Facts{}, at) }},
	{timeoff.StateDeclined, func(r *timeoff.Request, at time.Time) error { return r.Decline(at) }},
	{timeoff.StateCancelled, func(r *timeoff.Request, at time.Time) error { return r.Cancel(at) }},
}

var legalTransitions = map[[2]timeoff.State]bool{
	{timeoff.StateRequested, timeoff.StateApproved}:  true,
	{timeoff.StateRequested, timeoff.StateDeclined}:  true,
	{timeoff.StateRequested, timeoff.StateCancelled}: true,
	{timeoff.StateApproved, timeoff.StateCancelled}:  true,
}

func TestTheTransitions(t *testing.T) {
	for _, from := range []timeoff.State{timeoff.StateRequested, timeoff.StateApproved, timeoff.StateDeclined, timeoff.StateCancelled} {
		for _, d := range decisions {
			t.Run(string(from)+" to "+string(d.to), func(t *testing.T) {
				want := legalTransitions[[2]timeoff.State{from, d.to}]
				if timeoff.Allows(from, d.to) != want {
					t.Fatalf("Allows(%s, %s) = %v, want %v", from, d.to, !want, want)
				}
				if want {
					assertDecided(t, from, d)
					return
				}
				assertRefused(t, from, d)
			})
		}
	}
}

func assertDecided(t *testing.T, from timeoff.State, d decision) {
	t.Helper()
	at := t0.Add(time.Hour)
	r := inState(t, from)
	before := r.Snapshot()
	err := d.run(r, at)
	if err != nil || r.State() != d.to || r.Version() != shared.Version(before.Version+1) || !r.UpdatedAt().Equal(at) {
		t.Fatalf("err = %v, state %s, version %d, updated %v", err, r.State(), r.Version(), r.UpdatedAt())
	}
}

func assertRefused(t *testing.T, from timeoff.State, d decision) {
	t.Helper()
	r := inState(t, from)
	before := r.Snapshot()
	err := d.run(r, t0.Add(time.Hour))
	var te *timeoff.TransitionError
	if !errors.Is(err, timeoff.ErrIllegalTransition) || !errors.As(err, &te) || te.From != from || te.To != d.to {
		t.Fatalf("err = %v, want a transition error from %s to %s", err, from, d.to)
	}
	if r.Snapshot() != before || len(r.PullEvents()) != 0 {
		t.Fatalf("a refused decision changes nothing and raises nothing")
	}
}

func TestAnApprovalRaisesTimeOffApproved(t *testing.T) {
	at := t0.Add(time.Hour)
	r := inState(t, timeoff.StateRequested)
	if err := r.Approve(timeoff.Facts{}, at); err != nil {
		t.Fatal(err)
	}
	evs := r.PullEvents()
	want := timeoff.TimeOffApproved{
		Site: "WH1", TimeOffId: id1, AssociateId: "assoc-1", From: week(t).Start, To: week(t).End, Reason: timeoff.ReasonAnnualLeave, Version: 2, OccurredAt: at,
	}
	if len(evs) != 1 || evs[0] != want || evs[0].EventName() != "TimeOffApproved" {
		t.Fatalf("events = %#v, want %#v", evs, want)
	}
	if len(r.PullEvents()) != 0 {
		t.Fatalf("pulled events are forgotten")
	}
	if !r.Blocks() || !r.ApprovedAt().Equal(at) {
		t.Fatalf("an approved request blocks and carries the stamp")
	}
}

func TestTheCancellationOfAnApprovedRequestRaisesNothingAndKeepsTheApprovalStamp(t *testing.T) {
	r := inState(t, timeoff.StateApproved)
	approvedAt := r.ApprovedAt()
	at := t0.Add(time.Hour)
	if err := r.Cancel(at); err != nil {
		t.Fatal(err)
	}
	if len(r.PullEvents()) != 0 || r.Blocks() || r.Version() != 3 || !r.CancelledAt().Equal(at) || !r.ApprovedAt().Equal(approvedAt) {
		t.Fatalf("snapshot = %+v", r.Snapshot())
	}
}

func TestADeclineAndACancellationBeforeADecisionRaiseNothing(t *testing.T) {
	at := t0.Add(time.Hour)
	d := inState(t, timeoff.StateRequested)
	if err := d.Decline(at); err != nil || len(d.PullEvents()) != 0 || !d.DeclinedAt().Equal(at) || d.Blocks() {
		t.Fatalf("decline: %v", err)
	}
	c := inState(t, timeoff.StateRequested)
	if err := c.Cancel(at); err != nil || len(c.PullEvents()) != 0 || !c.CancelledAt().Equal(at) || !c.ApprovedAt().IsZero() {
		t.Fatalf("cancel: %v", err)
	}
}

func ref(n int) timeoff.AssignmentRef {
	return timeoff.AssignmentRef{Site: "WH1", From: date(2026, 12, 1), To: date(2026, 12, 14), ScheduledShiftId: shared.ScheduledShiftId("0194f5a0-7c3e-7a11-8b22-3c4d5e6f7a" + string(rune('0'+n/10)) + string(rune('0'+n%10)))}
}

func TestApprovalOverPublishedAssignmentsIsRefusedWhole(t *testing.T) {
	r := inState(t, timeoff.StateRequested)
	before := r.Snapshot()
	err := r.Approve(timeoff.Facts{Assignments: []timeoff.AssignmentRef{ref(1), ref(2)}, Total: 2}, t0.Add(time.Hour))
	o, ok := timeoff.AsOverlapsSchedule(err)
	if !errors.Is(err, timeoff.ErrOverlapsSchedule) || !ok || o.Total != 2 || len(o.Assignments) != 2 || o.Assignments[0] != ref(1) {
		t.Fatalf("err = %v", err)
	}
	if r.Snapshot() != before || len(r.PullEvents()) != 0 || r.Blocks() {
		t.Fatalf("a refused approval changes nothing and raises nothing")
	}
	if _, ok := timeoff.AsOverlapsSchedule(errors.New("x")); ok {
		t.Fatal("another error is not an overlap")
	}
}

func TestTheListOfARefusedApprovalIsCapped(t *testing.T) {
	var many []timeoff.AssignmentRef
	for i := 0; i < timeoff.MaxListedAssignments+1; i++ {
		many = append(many, ref(i%90+1))
	}
	err := inState(t, timeoff.StateRequested).Approve(timeoff.Facts{Assignments: many, Total: 450}, t0.Add(time.Hour))
	o, _ := timeoff.AsOverlapsSchedule(err)
	if len(o.Assignments) != timeoff.MaxListedAssignments || o.Total != 450 {
		t.Fatalf("listed %d of %d", len(o.Assignments), o.Total)
	}
	// A total the caller left out is the length of the list it gave.
	err = inState(t, timeoff.StateRequested).Approve(timeoff.Facts{Assignments: many[:3]}, t0.Add(time.Hour))
	if o, _ = timeoff.AsOverlapsSchedule(err); o == nil || o.Total != 3 {
		t.Fatalf("err = %v", err)
	}
	// A count with no list still refuses.
	if err := inState(t, timeoff.StateRequested).Approve(timeoff.Facts{Total: 1}, t0.Add(time.Hour)); !errors.Is(err, timeoff.ErrOverlapsSchedule) {
		t.Fatalf("err = %v", err)
	}
}

func TestTheStateIsJudgedBeforeTheFacts(t *testing.T) {
	err := inState(t, timeoff.StateApproved).Approve(timeoff.Facts{Total: 1, Assignments: []timeoff.AssignmentRef{ref(1)}}, t0.Add(time.Hour))
	if !errors.Is(err, timeoff.ErrIllegalTransition) || errors.Is(err, timeoff.ErrOverlapsSchedule) {
		t.Fatalf("err = %v", err)
	}
}

func TestACommandWithoutAnInstantIsRefused(t *testing.T) {
	r := submit(t)
	for name, err := range map[string]error{
		"approve": r.Approve(timeoff.Facts{}, time.Time{}), "decline": r.Decline(time.Time{}), "cancel": r.Cancel(time.Time{}),
	} {
		if !errors.Is(err, timeoff.ErrInvalidInstant) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if r.Version() != 1 {
		t.Fatalf("version = %d", r.Version())
	}
}

func TestAClockBehindTheLastChangeIsTakenAsTheLastChange(t *testing.T) {
	r := submit(t)
	if err := r.Approve(timeoff.Facts{}, t0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !r.ApprovedAt().Equal(t0) || !r.UpdatedAt().Equal(t0) {
		t.Fatalf("approved at %v, updated %v; want %v", r.ApprovedAt(), r.UpdatedAt(), t0)
	}
	if ev := r.PullEvents(); ev[0].(timeoff.TimeOffApproved).OccurredAt != t0 {
		t.Fatalf("the event never goes back in time: %v", ev)
	}
}

func TestAnIdIsAVersion7Uuid(t *testing.T) {
	if got, err := timeoff.NewId(string(id1)); err != nil || got != id1 || !got.Valid() || got.String() != string(id1) {
		t.Fatalf("id = %q, %v", got, err)
	}
	for _, bad := range []string{"", "0194f5a0-7c3e-4a11-8b22-3c4d5e6f7a81", string(id1) + " "} {
		if _, err := timeoff.NewId(bad); !errors.Is(err, timeoff.ErrInvalidId) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestStates(t *testing.T) {
	for _, s := range []timeoff.State{timeoff.StateRequested, timeoff.StateApproved, timeoff.StateDeclined, timeoff.StateCancelled} {
		if !s.Valid() {
			t.Errorf("%s", s)
		}
	}
	for _, s := range []timeoff.State{"", "requested", "PENDING"} {
		if s.Valid() {
			t.Errorf("%q", s)
		}
	}
}

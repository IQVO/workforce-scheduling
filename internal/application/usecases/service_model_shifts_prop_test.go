package usecases_test

import (
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var errNotFound = ports.ErrNotFound

// shiftRefusal is the refusal of scheduling from a pattern on a date, in the order the aggregate
// and the use case check: pattern, retired, weekday, then the natural key.
func (h *modelHarness) shiftRefusal(code string, d shared.LocalDate) error {
	switch err := h.patternRefusal(code); {
	case err != nil:
		return err
	case !runsOn(code, d):
		return calendar.ErrPatternDoesNotRun
	case h.idAt(code, d) != "":
		return calendar.ErrShiftAlreadyScheduled
	}
	return nil
}

func (h *modelHarness) add(t *rapid.T, v views.ShiftView, code string, d shared.LocalDate, start, end time.Time) {
	t.Helper()
	if _, taken := h.shifts[v.Id]; taken || v.Version != 1 || v.Status != "SCHEDULED" {
		t.Fatalf("created view %+v: want a fresh id at version 1", v)
	}
	h.shifts[v.Id] = &mShift{code: code, date: d, start: start, end: end, version: 1}
	h.order = append(h.order, v.Id)
	h.events++
}

func (h *modelHarness) Schedule(t *rapid.T) {
	code, d := h.drawCode(t), h.drawDate(t)
	v, err := h.e.svc.ScheduleShift(h.ctx, "WH1", code, d.String())
	want := h.shiftRefusal(code, d)
	if h.expect(t, fmt.Sprintf("schedule %s %s", code, d), "schedule:"+outcomeOf(want), err, want) {
		start, end := h.occurrence(code, d)
		h.add(t, v, code, d, start, end)
	}
}

func (h *modelHarness) Range(t *rapid.T) {
	code, from := h.drawCode(t), h.drawDate(t)
	to := from.AddDays(rapid.IntRange(0, 6).Draw(t, "span"))
	got, err := h.e.svc.ScheduleRange(h.ctx, "WH1", code, from.String(), to.String())
	want := h.patternRefusal(code)
	if !h.expect(t, fmt.Sprintf("range %s %s..%s", code, from, to), "range:"+outcomeOf(want), err, want) {
		return
	}
	var skipped []string
	created := 0
	for d := from; !d.After(to); d = d.AddDays(1) {
		switch {
		case !runsOn(code, d):
		case h.idAt(code, d) != "":
			skipped = append(skipped, d.String())
		default:
			start, end := h.occurrence(code, d)
			h.add(t, got.Created[created], code, d, start, end)
			created++
		}
	}
	if created != len(got.Created) || fmt.Sprint(skipped) != fmt.Sprint(got.Skipped) {
		t.Fatalf("range created %d (model %d), skipped %v (model %v)", len(got.Created), created, got.Skipped, skipped)
	}
	if len(skipped) > 0 {
		h.hit("range:skipped")
	}
}

func (h *modelHarness) Declare(t *rapid.T) {
	code, d := rapid.SampledFrom([]string{"X1", "X2"}).Draw(t, "oneOff"), h.drawDate(t)
	startH, minutes := rapid.IntRange(0, 23).Draw(t, "startHour"), rapid.SampledFrom([]int{10, 60, 480, 1000}).Draw(t, "length")
	start := time.Date(d.Year, d.Month, d.Day, startH, 0, 0, 0, time.UTC)
	end := start.Add(time.Duration(minutes) * time.Minute)
	v, err := h.e.svc.DeclareShift(h.ctx, usecases.DeclareShiftCmd{
		Site: "WH1", Code: code, Date: d.String(), Window: usecases.WindowInput{Start: start.Format(time.RFC3339), End: end.Format(time.RFC3339)},
	})
	var want error
	switch {
	case minutes < calendar.MinShiftMinutes || minutes > calendar.MaxShiftMinutes:
		want = calendar.ErrInvalidWindow
	case h.idAt(code, d) != "":
		want = calendar.ErrShiftAlreadyScheduled
	}
	if h.expect(t, fmt.Sprintf("declare %s %s", code, d), "declare:"+outcomeOf(want), err, want) {
		h.add(t, v, code, d, start, end)
	}
}

// drawWindow draws a new window for a shift: the same, moved within the day, on the next day, or too short.
func (h *modelHarness) drawWindow(t *rapid.T, s *mShift) (time.Time, time.Time) {
	day := time.Date(s.date.Year, s.date.Month, s.date.Day, 0, 0, 0, 0, time.UTC)
	switch rapid.SampledFrom([]string{"keep", "move", "move", "otherDay", "short"}).Draw(t, "windowKind") {
	case "keep":
		return s.start, s.end
	case "otherDay":
		start := day.Add(24 * time.Hour)
		return start, start.Add(8 * time.Hour)
	case "short":
		return s.start, s.start.Add(10 * time.Minute)
	}
	start := day.Add(time.Duration(rapid.IntRange(0, 20).Draw(t, "moveHour")) * time.Hour)
	return start, start.Add(8 * time.Hour)
}

// rescheduleRefusal follows the aggregate's order: cancelled, started, invalid window, another day, no change.
func (h *modelHarness) rescheduleRefusal(s *mShift, start, end time.Time) error {
	y, m, d := start.Date()
	switch {
	case s.cancelled:
		return calendar.ErrShiftCancelled
	case !h.e.clock.Now().Before(s.start):
		return calendar.ErrShiftStarted
	case end.Sub(start) < 30*time.Minute:
		return calendar.ErrInvalidWindow
	case y != s.date.Year || m != s.date.Month || d != s.date.Day:
		return calendar.ErrShiftDateChanged
	case start.Equal(s.start) && end.Equal(s.end):
		return calendar.ErrNoChange
	}
	return nil
}

func (h *modelHarness) Reschedule(t *rapid.T) {
	id := h.drawId(t)
	s := h.shifts[id]
	if s == nil {
		_, err := h.e.svc.RescheduleShift(h.ctx, id, usecases.WindowInput{Start: "2026-12-21T07:00:00Z", End: "2026-12-21T15:00:00Z"}, nil)
		h.expect(t, "reschedule of an unknown shift", "reschedule:unknown", err, errNotFound)
		return
	}
	start, end := h.drawWindow(t, s)
	_, err := h.e.svc.RescheduleShift(h.ctx, id, usecases.WindowInput{Start: start.Format(time.RFC3339), End: end.Format(time.RFC3339)}, nil)
	want := h.rescheduleRefusal(s, start, end)
	if h.expect(t, fmt.Sprintf("reschedule %s to %v-%v at %v", id, start, end, h.e.clock.Now()), "reschedule:"+wantName(want), err, want) {
		s.start, s.end, s.version = start, end, s.version+1
		h.events++
	}
}

func (h *modelHarness) Cancel(t *rapid.T) {
	id := h.drawId(t)
	v, err := h.e.svc.CancelShift(h.ctx, id, "SITE_CLOSED")
	s := h.shifts[id]
	var want error
	switch {
	case s == nil:
		want = errNotFound
	case s.cancelled:
		want = calendar.ErrAlreadyCancelled
	case !h.e.clock.Now().Before(s.end):
		want = calendar.ErrShiftEnded
	}
	if h.expect(t, fmt.Sprintf("cancel %s at %v", id, h.e.clock.Now()), "cancel:"+wantName(want), err, want) {
		s.cancelled, s.version = true, s.version+1
		h.frozen[id] = v
		h.events++
	}
}

// wantName names an expected refusal for the outcome counters.
func wantName(err error) string {
	if err == nil {
		return "ok"
	}
	return err.Error()
}

func TestPropServiceAgainstAModel(t *testing.T) {
	seen := map[string]int{}
	rapid.Check(t, func(rt *rapid.T) {
		h := newModelHarness(t, seen)
		rt.Repeat(map[string]func(*rapid.T){
			"":           h.checkInvariants,
			"tick":       h.Tick,
			"define":     h.Define,
			"redefine":   h.Redefine,
			"retire":     h.Retire,
			"schedule":   h.Schedule,
			"range":      h.Range,
			"declare":    h.Declare,
			"reschedule": h.Reschedule,
			"cancel":     h.Cancel,
		})
	})
	for _, outcome := range []string{
		"define:ok", "define:refused", "redefine:ok", "retire:ok", "retire:refused", "schedule:ok", "schedule:refused", "range:ok", "range:skipped",
		"declare:ok", "declare:refused", "reschedule:ok", "reschedule:unknown", "reschedule:" + calendar.ErrShiftStarted.Error(),
		"reschedule:" + calendar.ErrShiftCancelled.Error(), "reschedule:" + calendar.ErrNoChange.Error(), "reschedule:" + calendar.ErrShiftDateChanged.Error(),
		"reschedule:" + calendar.ErrInvalidWindow.Error(), "cancel:ok", "cancel:" + calendar.ErrAlreadyCancelled.Error(), "cancel:" + calendar.ErrShiftEnded.Error(),
	} {
		if seen[outcome] == 0 {
			t.Errorf("the property never reached %q", outcome)
		}
	}
}

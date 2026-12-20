package calendar_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// shiftModel is a plain reference model of one ScheduledShift on Monday 2026-12-21 (UTC).
type shiftModel struct {
	start, end time.Time
	breaks     []calendar.PlannedBreak
	cancelled  bool
	pending    int
	changes    int
}

type shiftHarness struct {
	s *calendar.ScheduledShift
	m *shiftModel
}

func (h *shiftHarness) checkInvariants(t *rapid.T) {
	if h.s.Version() != shared.Version(1+h.m.changes) {
		t.Fatalf("version = %d, want 1 + %d effective changes", h.s.Version(), h.m.changes)
	}
	if got := (h.s.Status() == calendar.ShiftStatusCancelled); got != h.m.cancelled {
		t.Fatalf("cancelled = %v, model %v", got, h.m.cancelled)
	}
	if w := h.s.Window(); !w.Start.Equal(h.m.start) || !w.End.Equal(h.m.end) || !reflect.DeepEqual(h.s.Breaks(), h.m.breaks) {
		t.Fatalf("window or breaks differ from the model: %v %v vs %v-%v %v", w, h.s.Breaks(), h.m.start, h.m.end, h.m.breaks)
	}
}

func (h *shiftHarness) refused(t *rapid.T, what string, err, want error) {
	if !errors.Is(err, want) {
		t.Fatalf("%s: error = %v, want %v", what, err, want)
	}
	if h.s.Version() != shared.Version(1+h.m.changes) {
		t.Fatalf("%s: a refused command changed the version", what)
	}
}

func (h *shiftHarness) reschedule(t *rapid.T) {
	offsets := []time.Duration{-2 * time.Hour, -time.Second, 0, time.Second}
	now := h.m.start.Add(rapid.SampledFrom(offsets).Draw(t, "nowOffset"))
	w := calendar.Window{Start: h.m.start, End: h.m.end}
	br := h.m.breaks
	if rapid.Bool().Draw(t, "change") {
		startMin := rapid.IntRange(0, 600).Draw(t, "startMinute")
		length := rapid.IntRange(30, 600).Draw(t, "length")
		w = calendar.Window{Start: monday.Add(-8*time.Hour + time.Duration(startMin)*time.Minute)}
		w.End = w.Start.Add(time.Duration(length) * time.Minute)
		br = nil
		if rapid.Bool().Draw(t, "withBreak") {
			br = []calendar.PlannedBreak{{OffsetMinutes: 0, Minutes: rapid.IntRange(5, 29).Draw(t, "breakMinutes"), Paid: rapid.Bool().Draw(t, "paid")}}
		}
	}
	err := h.s.Reschedule(now, w, br)
	switch {
	case h.m.cancelled:
		h.refused(t, "Reschedule of a cancelled shift", err, calendar.ErrShiftCancelled)
	case !now.Before(h.m.start):
		h.refused(t, "Reschedule at or after the start", err, calendar.ErrShiftStarted)
	case w.Start.Equal(h.m.start) && w.End.Equal(h.m.end) && reflect.DeepEqual(br, h.m.breaks):
		h.refused(t, "Reschedule to the same state", err, calendar.ErrNoChange)
	default:
		if err != nil {
			t.Fatalf("Reschedule(%v, %v): %v", now, w, err)
		}
		h.m.start, h.m.end, h.m.breaks = w.Start, w.End, br
		h.m.changes++
		h.m.pending++
	}
}

func (h *shiftHarness) cancel(t *rapid.T) {
	offsets := []time.Duration{-time.Hour, -time.Second, 0, time.Second}
	now := h.m.end.Add(rapid.SampledFrom(offsets).Draw(t, "nowOffset"))
	err := h.s.Cancel(now, "SITE_CLOSED")
	switch {
	case h.m.cancelled:
		h.refused(t, "Cancel of a cancelled shift", err, calendar.ErrAlreadyCancelled)
	case !now.Before(h.m.end):
		h.refused(t, "Cancel at or after the end", err, calendar.ErrShiftEnded)
	default:
		if err != nil {
			t.Fatalf("Cancel(%v): %v", now, err)
		}
		h.m.cancelled = true
		h.m.changes++
		h.m.pending++
	}
}

func (h *shiftHarness) pull(t *rapid.T) {
	events := h.s.PullEvents()
	if len(events) != h.m.pending {
		t.Fatalf("PullEvents returned %d events, model expects %d", len(events), h.m.pending)
	}
	for i, ev := range events {
		wantName := "ShiftScheduled"
		if h.m.cancelled && i == len(events)-1 {
			wantName = "ShiftCancelled"
		}
		if ev.EventName() != wantName {
			t.Fatalf("event %d is %s, want %s", i, ev.EventName(), wantName)
		}
	}
	h.m.pending = 0
	if again := h.s.PullEvents(); again != nil {
		t.Fatalf("a second PullEvents returned %v", again)
	}
}

func TestPropScheduledShiftAgainstAModel(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := declared(t)
		h := &shiftHarness{s: s, m: &shiftModel{start: monday, end: mondayE, breaks: lunch(), pending: 1}}
		t.Repeat(map[string]func(*rapid.T){
			"":           h.checkInvariants,
			"reschedule": h.reschedule,
			"cancel":     h.cancel,
			"pullEvents": h.pull,
		})
	})
}

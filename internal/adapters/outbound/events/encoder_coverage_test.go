package events_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const coverageSubject = "WH1/0194f3c2-7b1a-7c3e-8a5d-1234567890ab/PICK"

// coverageEvents drives a real coverage row through a plan of 15 heads against a published roster of 12 and then of
// 15, and returns what it raised in order: the opening of a gap of 3 (the row at version 2) and its closing (gap 0,
// version 3). The first computation, with the plan and no roster at all, is announced too (a gap of 15), so the row
// is at version 1 there; the spec examples are the second and the third event.
func coverageEvents(t *testing.T) []coverage.CoverageGapDetected {
	t.Helper()
	shift, err := shared.NewScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-1234567890ab")
	check(t, err)
	key := coverage.Key{Shift: shift, Path: "PICK"}
	need := &coverage.Need{Site: "WH1", Heads: 15, Version: 3}
	opened := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	var out []coverage.CoverageGapDetected
	var row *coverage.Row
	for i, published := range []int{0, 12, 15} {
		at := opened.Add(time.Duration(i) * time.Hour).Add(-time.Hour)
		next, _, raise, _ := coverage.Recompute(row, key, "WH1", coverage.Measure{Need: need, Published: published, ShiftSite: "WH1"}, at)
		if raise {
			out = append(out, next.Event(at))
		}
		row = &next
	}
	return out[1:]
}

// The coverage events, encoded from a real row, are the golden envelopes: the topic, the key and subject
// (site/scheduled_shift_id/path_id), the type with the coverage entity, the attributes and the data of each.
func TestCoverageEnvelopeGoldenFiles(t *testing.T) {
	evs := coverageEvents(t)
	if len(evs) != 2 {
		t.Fatalf("the fixture raised %d events: %v", len(evs), evs)
	}
	for i, name := range []string{"coverage_gap_opened", "coverage_gap_closed"} {
		t.Run(name, func(t *testing.T) {
			m, err := encoderWithID(goldenIDs[name]).Encode(context.Background(), evs[i])
			check(t, err)
			golden(t, name, m.Value)
			if m.Topic != "warehouse.workforce-scheduling.events" || string(m.Key) != coverageSubject || m.EventID != goldenIDs[name] {
				t.Fatalf("topic %q key %q id %q", m.Topic, m.Key, m.EventID)
			}
			if want := "com.warehouse.wms.workforce-scheduling.coverage.CoverageGapDetected"; m.EventType != want {
				t.Fatalf("type = %q, want %q", m.EventType, want)
			}
			if got := m.Headers; len(got) != 1 || got[0].Key != "content-type" || got[0].Value != "application/cloudevents+json; charset=UTF-8" {
				t.Fatalf("headers = %+v, want only the content type", got)
			}
		})
	}
}

// An event of a row that is not a valid key has no subject: the envelope refuses it, instead of publishing it under the
// key of another row.
func TestACoverageEventOfAnInvalidKeyIsRefused(t *testing.T) {
	ok := coverageEvents(t)[0]
	for name, mutate := range map[string]func(*coverage.CoverageGapDetected){
		"no site":               func(e *coverage.CoverageGapDetected) { e.Site = "" },
		"untrimmed site":        func(e *coverage.CoverageGapDetected) { e.Site = " WH1" },
		"a shift that is no id": func(e *coverage.CoverageGapDetected) { e.ScheduledShiftId = "nope" },
		"no path":               func(e *coverage.CoverageGapDetected) { e.Path = "" },
		"a path with a NUL":     func(e *coverage.CoverageGapDetected) { e.Path = "P\x00" },
	} {
		ev := ok
		mutate(&ev)
		if _, err := fixedEncoder().Encode(context.Background(), ev); err == nil {
			t.Errorf("%s: the event was encoded", name)
		}
	}
}

// The payload carries the instant in UTC whatever zone the clock of the process reads in.
func TestTheCoveragePayloadKeepsTheInstantInUTC(t *testing.T) {
	ev := coverageEvents(t)[0]
	ev.OccurredAt = time.Date(2026, 12, 21, 9, 0, 0, 123456000, time.FixedZone("far", -3*3600))
	m, err := fixedEncoder().Encode(context.Background(), ev)
	check(t, err)
	env := asJSONValue(t, m.Value).(map[string]any)
	if env["time"] != "2026-12-21T12:00:00.123456Z" || env["data"].(map[string]any)["occurred_at"] != "2026-12-21T12:00:00.123456Z" {
		t.Fatalf("time %v, occurred_at %v", env["time"], env["data"].(map[string]any)["occurred_at"])
	}
}

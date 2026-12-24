package events_test

import (
	"context"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const adherenceSubject = "WH1/0194f3c2-7b1a-7c3e-8a5d-1234567890ab/A-1001"

// adherenceEvents drives a real row of the adherence through a no show and a late start, and returns what it raised in
// order: the no show (version 2) and the late (version 3, the associate came 90 minutes after the start).
func adherenceEvents(t *testing.T) []adherence.ScheduleAdherenceMissed {
	t.Helper()
	shift, err := shared.NewScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-1234567890ab")
	check(t, err)
	day, err := shared.ParseLocalDate("2026-12-21")
	check(t, err)
	start := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	a := adherence.Assignment{
		Key: adherence.Key{Shift: shift, Associate: "A-1001"}, Site: "WH1", From: day, To: day, Day: day, Start: start, End: start.Add(8 * time.Hour),
	}
	cfg := adherence.DefaultConfig()
	cfg.FactsCollected = true
	var out []adherence.ScheduleAdherenceMissed
	var row []adherence.Row
	steps := []struct {
		at     time.Time
		events []adherence.Attendance
	}{
		{start.Add(-time.Hour), nil},
		{start.Add(time.Hour), nil},
		{start.Add(95 * time.Minute), []adherence.Attendance{{ID: "s1", Associate: "A-1001", Kind: adherence.Started, At: start.Add(90 * time.Minute)}}},
	}
	for _, s := range steps {
		o := adherence.Recompute(adherence.Scope{Assignments: []adherence.Assignment{a}, Stored: row, Events: s.events}, s.at, cfg)[0]
		if o.Missed != nil {
			out = append(out, *o.Missed)
		}
		row = []adherence.Row{o.Row}
	}
	return out
}

// The adherence events, encoded from a real row, are the golden envelopes: the topic, the key and subject
// (site/scheduled_shift_id/associate_id), the type with the adherence entity, the attributes and the data of each.
func TestAdherenceEnvelopeGoldenFiles(t *testing.T) {
	evs := adherenceEvents(t)
	if len(evs) != 2 || evs[0].Outcome != adherence.NoShow || evs[1].Outcome != adherence.Late {
		t.Fatalf("the fixture raised %+v", evs)
	}
	for i, name := range []string{"adherence_missed_no_show", "adherence_missed_late"} {
		t.Run(name, func(t *testing.T) {
			m, err := encoderWithID(goldenIDs[name]).Encode(context.Background(), evs[i])
			check(t, err)
			golden(t, name, m.Value)
			if m.Topic != "warehouse.workforce-scheduling.events" || string(m.Key) != adherenceSubject || m.EventID != goldenIDs[name] {
				t.Fatalf("topic %q key %q id %q", m.Topic, m.Key, m.EventID)
			}
			if want := "com.warehouse.wms.workforce-scheduling.adherence.ScheduleAdherenceMissed"; m.EventType != want {
				t.Fatalf("type = %q, want %q", m.EventType, want)
			}
			if got := m.Headers; len(got) != 1 || got[0].Key != "content-type" {
				t.Fatalf("headers = %+v, want only the content type", got)
			}
		})
	}
}

// An event of a row that is not a valid key, or that is neither late nor a no show, has no subject: the envelope refuses
// it, instead of publishing it under the key of another row.
func TestAnAdherenceEventOfAnInvalidKeyIsRefused(t *testing.T) {
	ok := adherenceEvents(t)[0]
	for name, mutate := range map[string]func(*adherence.ScheduleAdherenceMissed){
		"no site":               func(e *adherence.ScheduleAdherenceMissed) { e.Site = "" },
		"untrimmed site":        func(e *adherence.ScheduleAdherenceMissed) { e.Site = " WH1" },
		"a shift that is no id": func(e *adherence.ScheduleAdherenceMissed) { e.ScheduledShiftId = "nope" },
		"no associate":          func(e *adherence.ScheduleAdherenceMissed) { e.Associate = "" },
		"an associate with NUL": func(e *adherence.ScheduleAdherenceMissed) { e.Associate = "A\x00" },
		"an outcome on time":    func(e *adherence.ScheduleAdherenceMissed) { e.Outcome = adherence.OnTime },
		"no outcome":            func(e *adherence.ScheduleAdherenceMissed) { e.Outcome = "" },
	} {
		ev := ok
		mutate(&ev)
		if _, err := fixedEncoder().Encode(context.Background(), ev); err == nil {
			t.Errorf("%s: the event was encoded", name)
		}
	}
}

// The payload carries the instants in UTC whatever zone the clock of the process reads in.
func TestTheAdherencePayloadKeepsTheInstantsInUTC(t *testing.T) {
	ev := adherenceEvents(t)[1]
	zone := time.FixedZone("far", -3*3600)
	ev.OccurredAt = time.Date(2026, 12, 21, 9, 0, 0, 123456000, zone)
	ev.ScheduledStart = time.Date(2026, 12, 21, 5, 0, 0, 0, zone)
	m, err := fixedEncoder().Encode(context.Background(), ev)
	check(t, err)
	env := asJSONValue(t, m.Value).(map[string]any)
	data := env["data"].(map[string]any)
	if env["time"] != "2026-12-21T12:00:00.123456Z" || data["occurred_at"] != "2026-12-21T12:00:00.123456Z" || data["scheduled_start"] != "2026-12-21T08:00:00Z" {
		t.Fatalf("time %v, occurred_at %v, scheduled_start %v", env["time"], data["occurred_at"], data["scheduled_start"])
	}
	if data["minutes_late"] != float64(90) || data["version"] != float64(3) || data["outcome"] != "late" || data["associate_id"] != "A-1001" {
		t.Fatalf("%v", data)
	}
	for k := range data {
		switch k {
		case "site", "scheduled_shift_id", "associate_id", "outcome", "scheduled_start", "minutes_late", "version", "occurred_at":
		default:
			t.Errorf("the payload carries %q: no name, wage, cost or score belongs here", k)
		}
	}
}

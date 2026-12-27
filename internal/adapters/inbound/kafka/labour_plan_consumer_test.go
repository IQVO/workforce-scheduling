package kafka

import (
	"strings"
	"testing"

	segmentio "github.com/segmentio/kafka-go"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// Every classification a message can get, from the producer's own examples: what the consumer counts, whether the
// message goes to the dead-letter topic, and whether its offset is committed (always: nothing blocks the partition).
func TestEveryMessageGetsExactlyOneClassification(t *testing.T) {
	named := func() map[string]any { return example(t, "LabourPlanCommitted", "namesAScheduledShift") }
	legacy := func() map[string]any { return example(t, "LabourPlanCommitted", "derivedFromTheForecast") }
	cases := []struct {
		name    string
		message func() segmentio.Message
		outcome string // "" for a dead letter
	}{
		{"valid, names a scheduled shift", func() segmentio.Message { return messageOf(t, named()) }, usecases.OutcomeApplied},
		{"valid, legacy plan without a scheduled shift", func() segmentio.Message { return messageOf(t, legacy()) }, usecases.OutcomeUnmatched},
		{"valid, no shift start", func() segmentio.Message {
			return messageOf(t, example(t, "LabourPlanCommitted", "requestedWithoutShiftStart"))
		}, usecases.OutcomeUnmatched},
		{"the drift event of the same topic", func() segmentio.Message {
			return messageOf(t, example(t, "LabourPlanDriftDetected", "threeHeadsShort"))
		}, usecases.OutcomeUnknown},
		{"another type of the producer", func() segmentio.Message {
			e := named()
			e["type"] = "com.warehouse.wes.warehouse-planning.capacityplan.CapacityPlanCommitted"
			return messageOf(t, e)
		}, usecases.OutcomeUnknown},
		{"not json", func() segmentio.Message {
			return segmentio.Message{Topic: LabourPlanTopic, Key: []byte("k"), Value: []byte("{nope")}
		}, ""},
		{"a legacy flat envelope", func() segmentio.Message {
			return segmentio.Message{Topic: LabourPlanTopic, Key: []byte("k"), Value: []byte(`{"event_id":"1","event_type":"LabourPlanCommitted","data":{}}`)}
		}, ""},
		{"an unknown dataschema version", func() segmentio.Message {
			e := named()
			e["dataschema"] = "urn:warehouse:warehouse-planning:events:LabourPlanCommitted:v2"
			return messageOf(t, e)
		}, ""},
		{"the subject is not site/shift/path", func() segmentio.Message {
			e := named()
			e["subject"] = "SIM1/SHIFT-AM/PACK"
			return messageOf(t, e)
		}, ""},
		{"the subject is not site/shift/path while the key is", func() segmentio.Message {
			e := named()
			e["subject"] = "SIM1/SHIFT-AM/PACK"
			m := messageOf(t, e)
			m.Key = []byte(withKey(named()))
			return m
		}, ""},
		{"the Kafka key is not site/shift/path", func() segmentio.Message {
			m := messageOf(t, named())
			m.Key = []byte("SIM1/SHIFT-AM/PACK")
			return m
		}, ""},
		{"no Kafka key", func() segmentio.Message { m := messageOf(t, named()); m.Key = nil; return m }, ""},
		{"negative heads", func() segmentio.Message { return messageOf(t, withData(named(), map[string]any{"planned_heads": -1})) }, ""},
		{"fractional heads", func() segmentio.Message { return messageOf(t, withData(named(), map[string]any{"planned_heads": 1.5})) }, ""},
		{"heads as text", func() segmentio.Message { return messageOf(t, withData(named(), map[string]any{"planned_heads": "4"})) }, ""},
		{"heads beyond a column", func() segmentio.Message {
			return messageOf(t, withData(named(), map[string]any{"planned_heads": 4294967296}))
		}, ""},
		{"version zero", func() segmentio.Message { return messageOf(t, withData(named(), map[string]any{"version": 0})) }, ""},
		{"negative version", func() segmentio.Message { return messageOf(t, withData(named(), map[string]any{"version": -3})) }, ""},
		{"unknown heads source", func() segmentio.Message {
			return messageOf(t, withData(named(), map[string]any{"heads_source": "guess"}))
		}, ""},
		{"zero hours", func() segmentio.Message { return messageOf(t, withData(named(), map[string]any{"hours": 0})) }, ""},
		{"zero rate", func() segmentio.Message {
			return messageOf(t, withData(named(), map[string]any{"rate_units_per_hour": 0}))
		}, ""},
		{"negative stations", func() segmentio.Message {
			return messageOf(t, withData(named(), map[string]any{"installed_stations": -1}))
		}, ""},
		{"a shift start that is no instant", func() segmentio.Message {
			return messageOf(t, withData(named(), map[string]any{"shift_start": "tomorrow"}))
		}, ""},
		{"a shift start at the zero instant, which the model reads as absent", func() segmentio.Message {
			return messageOf(t, withData(named(), map[string]any{"shift_start": "0001-01-01T00:00:00Z"}))
		}, ""},
		{"the zero instant written with an offset", func() segmentio.Message {
			return messageOf(t, withData(named(), map[string]any{"shift_start": "0001-01-01T01:00:00+01:00"}))
		}, ""},
		{"a shift start one second after the zero instant", func() segmentio.Message {
			return messageOf(t, withData(named(), map[string]any{"shift_start": "0001-01-01T00:00:01Z"}))
		}, usecases.OutcomeApplied},
		{"a scheduled shift that is no uuid", func() segmentio.Message {
			return messageOf(t, withData(named(), map[string]any{"scheduled_shift_id": "nope"}))
		}, ""},
		{"an empty scheduled shift", func() segmentio.Message {
			return messageOf(t, withData(named(), map[string]any{"scheduled_shift_id": ""}))
		}, ""},
		{"a path of nothing", func() segmentio.Message {
			e := withData(named(), map[string]any{"path_id": ""})
			e["subject"] = "SIM1/SHIFT-AM/"
			return messageOf(t, e)
		}, ""},
	}
	for _, field := range []string{"site_id", "shift_id", "path_id", "planned_heads", "rate_units_per_hour", "hours", "installed_stations", "heads_source", "version"} {
		cases = append(cases, struct {
			name    string
			message func() segmentio.Message
			outcome string
		}{"missing " + field, func() segmentio.Message { return messageOf(t, withData(named(), map[string]any{field: nil})) }, ""})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.mustRun(t, c.message())
			if len(h.reader.committed) != 1 {
				t.Fatalf("the message must be committed past: %d commits", len(h.reader.committed))
			}
			if c.outcome == "" {
				if len(h.dlq.written) != 1 || h.observer.count(usecases.OutcomePoison) != 1 || len(h.observer.outcomes) != 1 {
					t.Fatalf("a poison message: dead letters %d, outcomes %v", len(h.dlq.written), h.observer.outcomes)
				}
				return
			}
			if len(h.dlq.written) != 0 || len(h.observer.outcomes) != 1 || h.observer.outcomes[0] != c.outcome {
				t.Fatalf("outcome %v, dead letters %d, want %q", h.observer.outcomes, len(h.dlq.written), c.outcome)
			}
		})
	}
}

// A dead letter carries the raw message and says where it was read, why it failed and when.
func TestADeadLetterCarriesTheRawMessageAndTheReason(t *testing.T) {
	h := newHarness(t)
	bad := messageOf(t, withData(example(t, "LabourPlanCommitted", "namesAScheduledShift"), map[string]any{"planned_heads": -2}))
	h.mustRun(t, bad)
	got := h.dlq.written[0]
	if string(got.Value) != string(bad.Value) || string(got.Key) != string(bad.Key) {
		t.Fatal("the dead letter must be the raw message")
	}
	headers := map[string]string{}
	for _, hd := range got.Headers {
		headers[hd.Key] = string(hd.Value)
	}
	if headers["x-dlq-source-topic"] != LabourPlanTopic || !strings.Contains(headers["x-dlq-error"], "planned_heads") || headers["x-dlq-failed-at"] == "" {
		t.Fatalf("headers = %v", headers)
	}
}

// The plan reaches the copy and the coverage; the same id again changes nothing; an equal and a lower version are
// stale; a higher one applies; many in a row out of order keep the highest.
func TestTheCopyKeepsTheHighestVersionWhateverTheOrder(t *testing.T) {
	h := newHarness(t)
	at := func(version int, heads int, id string) segmentio.Message {
		e := withData(example(t, "LabourPlanCommitted", "namesAScheduledShift"), map[string]any{"version": version, "planned_heads": heads})
		e["id"] = id
		return messageOf(t, e)
	}
	h.mustRun(t, at(3, 15, "id-1"), at(3, 15, "id-1"), at(3, 99, "id-2"), at(2, 98, "id-3"), at(7, 20, "id-4"), at(5, 97, "id-5"), at(6, 96, "id-6"), at(7, 95, "id-7"))
	want := []string{usecases.OutcomeApplied, usecases.OutcomeDuplicate, usecases.OutcomeStale, usecases.OutcomeStale, usecases.OutcomeApplied, usecases.OutcomeStale, usecases.OutcomeStale, usecases.OutcomeStale}
	if got := h.observer.outcomes; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("outcomes = %v, want %v", got, want)
	}
	if row := h.row(t, namedShift, "PICK"); row.Required != 20 || row.RequiredVersion != 7 {
		t.Fatalf("row = %+v", row)
	}
	if h.observer.applied != 2 {
		t.Fatalf("the last-applied stamp moved %d times, want 2", h.observer.applied)
	}
	if len(h.reader.committed) != 8 {
		t.Fatalf("committed %d of 8", len(h.reader.committed))
	}
}

func TestAPlanWithoutAScheduledShiftIsKeptAndFeedsNoRow(t *testing.T) {
	h := newHarness(t)
	h.mustRun(t, messageOf(t, example(t, "LabourPlanCommitted", "derivedFromTheForecast")))
	if h.observer.applied != 1 {
		t.Fatalf("a kept legacy plan changed the copy: the last-applied stamp moved %d times, want 1", h.observer.applied)
	}
	if n, err := h.store.CoverageReader().CountUnmatched(t.Context()); err != nil || n != 1 {
		t.Fatalf("unmatched = %d, %v", n, err)
	}
	if rows, _ := h.store.CoverageReader().List(t.Context(), coverageListAll()); len(rows) != 0 {
		t.Fatalf("a legacy plan made rows: %+v", rows)
	}
}

func TestAPlanThatNamesAShiftRaisesTheEvaluationAndTheGapEventOnce(t *testing.T) {
	h := newHarness(t)
	h.mustRun(t, messageOf(t, example(t, "LabourPlanCommitted", "namesAScheduledShift")))
	evs := h.store.EventNames()
	if len(evs) != 2 || evs[0] != "CoverageEvaluated" || evs[1] != "CoverageGapDetected" {
		t.Fatalf("events = %v", evs)
	}
	if h.row(t, namedShift, "PICK").Gap != 15 {
		t.Fatalf("row = %+v", h.row(t, namedShift, "PICK"))
	}
}

// A shift start that is no instant and one that is the zero instant are both refused, each for its own reason: the
// reason is what an operator reads in the dead letter.
func TestAShiftStartIsRefusedForItsOwnReason(t *testing.T) {
	for start, want := range map[string]string{
		"tomorrow":             "not an RFC 3339 instant",
		"0001-01-01T00:00:00Z": "zero instant",
	} {
		event := withData(example(t, "LabourPlanCommitted", "namesAScheduledShift"), map[string]any{"shift_start": start})
		_, err := decodeLabourPlan(messageOf(t, event).Value, []byte(event["subject"].(string)))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("shift_start %q: error %v, want one saying %q", start, err, want)
		}
	}
}

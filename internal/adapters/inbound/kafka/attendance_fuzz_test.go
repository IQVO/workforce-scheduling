package kafka

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	segmentio "github.com/segmentio/kafka-go"
)

var fuzzedAttendanceTypes = []string{
	typeShiftStarted,
	typeShiftEnded,
	"com.warehouse.wes.workforce-management.shiftplan.ShiftPlanCommitted",
	"com.warehouse.wms.somebody.else.Unrelated",
}

var fuzzedAttendanceSchemas = []string{dataSchemaShiftStarted, dataSchemaShiftEnded, "urn:x:y:z:v1"}

// fuzzAttendanceEnvelope wraps data (any bytes) in a CloudEvents 1.0 structured-mode envelope. Valid JSON is embedded as the
// data object, anything else as a string.
func fuzzAttendanceEnvelope(id, typ, schema, subject, at string, data []byte) []byte {
	env := map[string]any{
		"specversion": "1.0", "id": id, "source": "/fuzz", "type": typ, "subject": subject, "dataschema": schema,
		"time": at, "datacontenttype": "application/json",
	}
	if json.Valid(data) {
		env["data"] = json.RawMessage(data)
	} else {
		env["data"] = string(data)
	}
	b, err := json.Marshal(env)
	if err != nil {
		return nil
	}
	return b
}

// checkAttendanceOutcome asserts what every handled message must leave behind: the offset committed once, at most one fact
// stored (or one dead letter, never both), and a dead letter carrying the raw bytes.
func checkAttendanceOutcome(t *testing.T, h *attendanceHarness, raw []byte, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("handleFetched returned %v for a store that never fails (raw %q)", err, raw)
	}
	if len(h.reader.committed) != 1 {
		t.Fatalf("committed %d offsets, want exactly 1 (raw %q)", len(h.reader.committed), raw)
	}
	if stored := len(h.store.AttendanceFacts()); stored > 1 || stored+len(h.dlq.written) > 1 {
		t.Fatalf("one message produced %d stored facts and %d dead letters (raw %q)", stored, len(h.dlq.written), raw)
	}
	if len(h.dlq.written) == 1 && string(h.dlq.written[0].Value) != string(raw) {
		t.Fatalf("the dead letter altered the raw value (raw %q, dead letter %q)", raw, h.dlq.written[0].Value)
	}
}

// handleOne runs one message through the consumer under a deadline, so a loop that never ends is an assertion, not a hang.
func handleOne(t *testing.T, h *attendanceHarness, msg segmentio.Message) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return h.consumer.handleFetched(ctx, msg)
}

// FuzzDecodeAttendance: any bytes as the value and the key of a message never panic the decoder, and what it calls a
// relevant fact carries an id, an associate equal to the key and a time.
func FuzzDecodeAttendance(f *testing.F) {
	f.Add([]byte(`{"specversion":"1.0","id":"a","source":"/s","type":"`+typeShiftStarted+`","subject":"A1","dataschema":"`+dataSchemaShiftStarted+`","time":"2026-12-21T08:00:00Z","data":{"associate_id":"A1","site_code":"WH1"}}`), []byte("A1"))
	f.Add([]byte(`not json`), []byte{})
	f.Add([]byte{0x00, 0xff, '{'}, []byte("k"))
	f.Fuzz(func(t *testing.T, raw, key []byte) {
		m, err := decodeAttendance(raw, key)
		if err == nil && m.relevant && (m.rec.ID == "" || m.rec.Associate.String() != string(key) || m.rec.At.IsZero()) {
			t.Fatalf("a relevant fact that breaks the contract: %+v (raw %q key %q)", m, raw, key)
		}
	})
}

// FuzzAttendanceConsumerEventData: a well-formed CloudEvent envelope around ANY data payload, id, subject, type and time
// never panics the consumer and never makes it return an error; the offset is committed once and at most one fact is stored.
func FuzzAttendanceConsumerEventData(f *testing.F) {
	f.Add(uint8(0), uint8(0), "ev-1", "A1", "2026-12-21T08:00:00Z", []byte(`{"associate_id":"A1","site_code":"WH1"}`))
	f.Add(uint8(1), uint8(1), "ev-2", "A1", "2026-12-21T08:00:00Z", []byte(`{"associate_id":"A1"}`))
	f.Add(uint8(0), uint8(0), "ev-3", "A1", "2026-12-21T08:00:00Z", []byte(`{"associate_id":"A1","site_code":""}`))
	f.Add(uint8(0), uint8(0), "ev-4", "A1", "2999-01-01T00:00:00Z", []byte(`{"associate_id":"A1","site_code":"WH1"}`))
	f.Add(uint8(0), uint8(0), "", "", "not a time", []byte(`null`))
	f.Add(uint8(2), uint8(2), "ev-5", "x", "2026-12-21T08:00:00Z", []byte(`{}`))
	f.Add(uint8(0), uint8(0), "ev-6", "A\x001", "2026-12-21T08:00:00Z", []byte(`{"associate_id":"A\u00001","site_code":"WH1"}`))
	f.Fuzz(func(t *testing.T, typeIdx, schemaIdx uint8, id, subject, at string, data []byte) {
		raw := fuzzAttendanceEnvelope(id, fuzzedAttendanceTypes[int(typeIdx)%len(fuzzedAttendanceTypes)], fuzzedAttendanceSchemas[int(schemaIdx)%len(fuzzedAttendanceSchemas)], subject, at, data)
		if raw == nil {
			t.Skip()
		}
		h := newAttendanceHarness(t)
		err := handleOne(t, h, segmentio.Message{Topic: AttendanceTopic, Key: []byte(subject), Value: raw})
		checkAttendanceOutcome(t, h, raw, err)
	})
}

// FuzzAttendanceConsumerRawMessage: any bytes at all on the topic never panic the consumer and never make it return an error
// (a non-CloudEvent is dead-lettered, then committed).
func FuzzAttendanceConsumerRawMessage(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Add([]byte{0x00, 0xff, '{'})
	f.Add([]byte(`{"event_id":"x","event_type":"AssociateShiftStarted","payload":{}}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		h := newAttendanceHarness(t)
		err := handleOne(t, h, segmentio.Message{Topic: AttendanceTopic, Value: raw})
		checkAttendanceOutcome(t, h, raw, err)
	})
}

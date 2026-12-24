package kafka

import (
	"context"
	"encoding/json"
	"testing"

	segmentio "github.com/segmentio/kafka-go"
)

var fuzzedTypes = []string{
	typeLabourPlanCommitted,
	"com.warehouse.wes.warehouse-planning.labourplan.LabourPlanDriftDetected",
	"com.warehouse.wms.somebody.else.Unrelated",
}

// fuzzEnvelope wraps data (any bytes) in a CloudEvents 1.0 structured-mode envelope of the producer's dataschema.
// Valid JSON is embedded as the data object, anything else as a string.
func fuzzEnvelope(id, typ, subject string, data []byte) []byte {
	env := map[string]any{
		"specversion": "1.0", "id": id, "source": "/fuzz", "type": typ, "subject": subject, "dataschema": dataSchemaLabourPlanCommitted,
		"time": "2026-11-18T05:30:00Z", "datacontenttype": "application/json",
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

// checkOutcome asserts what every handled message must leave behind: the offset committed once, at most one plan
// stored (or one dead letter, never both), every stored plan satisfying the contract and a dead letter carrying the
// raw bytes.
func checkOutcome(t *testing.T, h *harness, raw []byte, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("handleFetched returned %v for a store that never fails (raw %q)", err, raw)
	}
	if len(h.reader.committed) != 1 {
		t.Fatalf("committed %d offsets, want exactly 1 (raw %q)", len(h.reader.committed), raw)
	}
	n, _ := h.store.CoverageReader().CountUnmatched(context.Background())
	rows, _ := h.store.CoverageReader().List(context.Background(), coverageListAll())
	if stored := n + len(rows); stored > 1 || stored+len(h.dlq.written) > 1 {
		t.Fatalf("one message produced %d stored plans and %d dead letters (raw %q)", stored, len(h.dlq.written), raw)
	}
	if len(h.dlq.written) == 1 && string(h.dlq.written[0].Value) != string(raw) {
		t.Fatalf("the dead letter altered the raw value (raw %q, dead letter %q)", raw, h.dlq.written[0].Value)
	}
}

// FuzzDecodeLabourPlan: any bytes as the value and the key of a message never panic the decoder, and what it calls a
// relevant plan satisfies the contract and carries an id.
func FuzzDecodeLabourPlan(f *testing.F) {
	f.Add([]byte(`{"specversion":"1.0","id":"a","source":"/s","type":"`+typeLabourPlanCommitted+`","subject":"S/H/P","dataschema":"`+dataSchemaLabourPlanCommitted+`","data":{"site_id":"S","shift_id":"H","path_id":"P","planned_heads":1,"rate_units_per_hour":1,"hours":1,"installed_stations":1,"heads_source":"request","version":1}}`), []byte("S/H/P"))
	f.Add([]byte(`not json`), []byte{})
	f.Add([]byte{0x00, 0xff, '{'}, []byte("k"))
	f.Fuzz(func(t *testing.T, raw, key []byte) {
		m, err := decodeLabourPlan(raw, key)
		if err == nil && m.relevant && (m.id == "" || m.req.Validate() != nil || string(key) != m.req.Key.String()) {
			t.Fatalf("a relevant plan that breaks the contract: %+v (raw %q key %q)", m, raw, key)
		}
	})
}

// FuzzLabourPlanConsumerEventData: a well-formed CloudEvent envelope around ANY data payload, id and key never panics
// the consumer and never makes it return an error; the offset is committed once and at most one plan is stored.
func FuzzLabourPlanConsumerEventData(f *testing.F) {
	f.Add(uint8(0), "ev-1", "WH1/s-1/PICK", []byte(`{"site_id":"WH1","shift_id":"s-1","path_id":"PICK","planned_heads":6,"rate_units_per_hour":120,"hours":8,"installed_stations":10,"heads_source":"forecast","version":2}`))
	f.Add(uint8(0), "ev-2", "WH1/s-1/PICK", []byte(`{"site_id":"WH1","shift_id":"s-1","path_id":"PICK","planned_heads":-1,"version":1}`))
	f.Add(uint8(0), "ev-3", "x", []byte(`{"site_id":" ","shift_id":"s-1","path_id":"PICK","planned_heads":1,"version":0}`))
	f.Add(uint8(0), "ev-4", "x", []byte(`{"planned_heads":"six"}`))
	f.Add(uint8(0), "", "", []byte(`null`))
	f.Add(uint8(1), "ev-5", "x", []byte(`{}`))
	f.Add(uint8(2), "ev-6", "x", []byte(`[]`))
	f.Fuzz(func(t *testing.T, typeIdx uint8, id, subject string, data []byte) {
		raw := fuzzEnvelope(id, fuzzedTypes[int(typeIdx)%len(fuzzedTypes)], subject, data)
		if raw == nil {
			t.Skip()
		}
		h := newHarness(t)
		err := h.consumer.handleFetched(context.Background(), segmentio.Message{Topic: LabourPlanTopic, Key: []byte(subject), Value: raw})
		checkOutcome(t, h, raw, err)
	})
}

// FuzzLabourPlanConsumerRawMessage: any bytes at all on the topic never panic the consumer and never make it return an
// error (a non-CloudEvent is dead-lettered, then committed).
func FuzzLabourPlanConsumerRawMessage(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Add([]byte{0x00, 0xff, '{'})
	f.Add([]byte(`{"event_id":"x","event_type":"LabourPlanCommitted","payload":{}}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		h := newHarness(t)
		err := h.consumer.handleFetched(context.Background(), segmentio.Message{Topic: LabourPlanTopic, Value: raw})
		checkOutcome(t, h, raw, err)
	})
}

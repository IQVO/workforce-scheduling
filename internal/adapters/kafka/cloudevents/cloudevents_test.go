package cloudevents

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"pgregory.net/rapid"
)

// These tests are generic over the per-repo constants, so they pass
// unchanged in every instantiated repo. Each repo ALSO needs a golden
// exact-JSON test per published `type` next to its publisher (fleet
// Event Standard §6) — this file only proves the helper itself.

type samplePayload struct {
	Ref string `json:"ref"`
	N   int    `json:"n"`
}

func sampleSpec() Spec {
	return Spec{
		ID:        "6f1c2b7e-4c3a-4a1d-9f0b-6c2b8a7d1e33",
		Entity:    "sample",
		EventName: "SampleHappened",
		Subject:   "agg-1",
		Time:      time.Date(2026, 9, 30, 12, 0, 0, 0, time.FixedZone("BRT", -3*3600)),
		Stream:    StreamEvents,
		Version:   1,
		Data:      samplePayload{Ref: "r-1", N: 3},
	}
}

func TestNewProducesStructuredCloudEvent(t *testing.T) {
	b, err := New(sampleSpec())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	want := map[string]any{
		"specversion":     "1.0",
		"id":              "6f1c2b7e-4c3a-4a1d-9f0b-6c2b8a7d1e33",
		"source":          Source,
		"type":            "com.warehouse." + Subdomain + "." + Context + ".sample.SampleHappened",
		"subject":         "agg-1",
		"time":            "2026-09-30T15:00:00Z",
		"datacontenttype": "application/json",
		"dataschema":      "urn:warehouse:" + Repo + ":events:SampleHappened:v1",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	data, ok := got["data"].(map[string]any)
	if !ok || data["ref"] != "r-1" || data["n"] != float64(3) {
		t.Errorf("data = %v, want {ref:r-1 n:3}", got["data"])
	}
	for _, legacy := range []string{"event_id", "event_type", "occurred_at", "schema_version"} {
		if _, present := got[legacy]; present {
			t.Errorf("legacy flat-envelope field %q present", legacy)
		}
	}
}

func TestNewRejectsEmptySubject(t *testing.T) {
	s := sampleSpec()
	s.Subject = ""
	if _, err := New(s); err == nil {
		t.Fatal("New with empty subject: want error, got nil")
	}
}

func TestContentTypeHeader(t *testing.T) {
	h := ContentTypeHeader()
	if h.Key != "content-type" || string(h.Value) != "application/cloudevents+json; charset=UTF-8" {
		t.Errorf("header = %s: %s", h.Key, h.Value)
	}
}

func TestDecodeRoundTrip(t *testing.T) {
	b, err := New(sampleSpec())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	e, err := Decode(b)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if e.ID() != "6f1c2b7e-4c3a-4a1d-9f0b-6c2b8a7d1e33" || e.Subject() != "agg-1" {
		t.Errorf("id/subject = %s/%s", e.ID(), e.Subject())
	}
	var p samplePayload
	if err := e.DataAs(&p); err != nil || p.Ref != "r-1" || p.N != 3 {
		t.Errorf("DataAs = %+v, %v", p, err)
	}
}

func TestDecodeRejectsLegacyFlatEnvelope(t *testing.T) {
	legacy := []byte(`{"event_id":"x","event_type":"SampleHappened","occurred_at":"2026-09-30T15:00:00Z","source":"svc","data":{}}`)
	if _, err := Decode(legacy); !errors.Is(err, ErrNotCloudEvent) {
		t.Fatalf("Decode(legacy) err = %v, want ErrNotCloudEvent", err)
	}
}

func TestDecodeRejectsGarbage(t *testing.T) {
	if _, err := Decode([]byte("not json")); !errors.Is(err, ErrNotCloudEvent) {
		t.Fatalf("Decode(garbage) err = %v, want ErrNotCloudEvent", err)
	}
}

// FuzzDecode feeds Decode the bytes a consumer reads off a topic. Whatever arrives, Decode must not panic and
// must either return a valid CloudEvents 1.0 event or an error wrapping ErrNotCloudEvent: that sentinel is
// what makes a consumer DLQ/skip the message instead of retrying it forever.
func FuzzDecode(f *testing.F) {
	valid, err := New(sampleSpec())
	if err != nil {
		f.Fatalf("New: %v", err)
	}
	for _, seed := range [][]byte{
		valid, valid[:len(valid)/2], nil, []byte("{}"), []byte("null"), []byte("[]"), []byte("not json"),
		[]byte(`{"event_id":"x","event_type":"SampleHappened","occurred_at":"2026-09-30T15:00:00Z","source":"svc","data":{}}`),
		[]byte(`{"specversion":"1.0"}`),
		[]byte(`{"specversion":"0.3","id":"1","source":"/s","type":"t"}`),
		[]byte(`{"specversion":"1.0","id":"","source":"/s","type":"t"}`),
		[]byte(`{"specversion":"1.0","id":"1","source":"/s","type":"t","time":"yesterday"}`),
		[]byte(`{"specversion":"1.0","id":"1","source":"/s","type":"t","data_base64":"!!"}`),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		e, err := Decode(in)
		if err != nil {
			if !errors.Is(err, ErrNotCloudEvent) {
				t.Fatalf("Decode(%q) error %v does not wrap ErrNotCloudEvent", in, err)
			}
			return
		}
		if e.SpecVersion() != SpecVersion || e.ID() == "" || e.Source() == "" || e.Type() == "" || e.Validate() != nil {
			t.Fatalf("Decode(%q) accepted an event that is not CloudEvents 1.0: %s", in, e.String())
		}
	})
}

// FuzzNewDecodeRoundTrip: an event this service can PRODUCE must be one it can CONSUME. For arbitrary spec
// fields New either refuses (an error, never a panic) or returns bytes that Decode accepts, with the
// identity attributes intact.
func FuzzNewDecodeRoundTrip(f *testing.F) {
	f.Add("6f1c2b7e-4c3a-4a1d-9f0b-6c2b8a7d1e33", "sample", "SampleHappened", "agg-1", StreamEvents, 1, "r-1", 3)
	f.Add("", "sample", "SampleHappened", "agg-1", StreamEvents, 1, "r", 0)
	f.Add("id", "", "", "s", "", 0, "", -1)
	f.Add("id", "a b", "N\xff", "s\n", "events", -5, "\x00", 1<<40)
	f.Fuzz(func(t *testing.T, id, entity, eventName, subject, stream string, version int, ref string, n int) {
		spec := Spec{ID: id, Entity: entity, EventName: eventName, Subject: subject, Time: time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC),
			Stream: stream, Version: version, Data: samplePayload{Ref: ref, N: n}}
		b, err := New(spec)
		if err != nil {
			return
		}
		e, err := Decode(b)
		if err != nil {
			t.Fatalf("New produced bytes Decode refuses: %v\n%s", err, b)
		}
		// The SDK trims surrounding whitespace of id, type and subject when it writes them, so the oracle
		// compares trimmed values. (Consequence: a whitespace-only subject passes New's empty-subject guard
		// and is published WITHOUT a subject; recorded as an observation, not changed here.)
		if utf8.ValidString(id) && utf8.ValidString(subject) && (e.ID() != strings.TrimSpace(id) || e.Subject() != strings.TrimSpace(subject)) {
			t.Fatalf("id/subject changed in transit: %q/%q -> %q/%q", id, subject, e.ID(), e.Subject())
		}
		if utf8.ValidString(entity) && utf8.ValidString(eventName) && e.Type() != strings.TrimSpace(Type(entity, eventName)) {
			t.Fatalf("type changed in transit: %q -> %q", Type(entity, eventName), e.Type())
		}
	})
}

// TestNewDecodeRoundTripProp: for every well-formed spec, Decode(New(spec)) returns what was put in
// (identity attributes, the occurred-at instant in UTC, and the JSON payload).
func TestNewDecodeRoundTripProp(t *testing.T) {
	word := rapid.StringMatching(`[A-Za-z][A-Za-z0-9]{0,15}`)
	rapid.Check(t, func(t *rapid.T) {
		at := time.Unix(rapid.Int64Range(0, 4_000_000_000).Draw(t, "unix seconds"), rapid.Int64Range(0, 999_999_999).Draw(t, "nanos")).In(time.FixedZone("Z", rapid.IntRange(-12, 14).Draw(t, "offset hours")*3600))
		in := Spec{
			ID:        rapid.StringMatching(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`).Draw(t, "id"),
			Entity:    word.Draw(t, "entity"),
			EventName: word.Draw(t, "event name"),
			Subject:   rapid.StringMatching(`[!-~]([ -~]{0,38}[!-~])?`).Draw(t, "subject"),
			Time:      at,
			Stream:    rapid.SampledFrom([]string{StreamEvents, StreamAnalytics}).Draw(t, "stream"),
			Version:   rapid.IntRange(1, 9).Draw(t, "version"),
			Data:      samplePayload{Ref: rapid.String().Draw(t, "ref"), N: rapid.Int().Draw(t, "n")},
		}
		b, err := New(in)
		if err != nil {
			t.Fatalf("New(%+v): %v", in, err)
		}
		e, err := Decode(b)
		if err != nil {
			t.Fatalf("Decode(New(%+v)): %v", in, err)
		}
		if e.ID() != in.ID || e.Subject() != in.Subject || e.Type() != Type(in.Entity, in.EventName) ||
			e.DataSchema() != DataSchema(in.Stream, in.EventName, in.Version) || e.Source() != Source || !e.Time().Equal(in.Time) {
			t.Fatalf("attributes changed in transit:\n in  %+v\n out %s", in, e.String())
		}
		var out samplePayload
		if err := e.DataAs(&out); err != nil || out != in.Data.(samplePayload) {
			t.Fatalf("payload %+v -> %+v (%v)", in.Data, out, err)
		}
	})
}

//go:build integration

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/testing/kafkatest"
	"github.com/claudioed/workforce-scheduling/internal/testing/pgtest"
)

// A missing KAFKA_BROKERS is a boot error that names it, raised before the listener binds.
func TestMissingKafkaBrokersIsABootErrorBeforeTheListenerBinds(t *testing.T) {
	listened := false
	err := runWith(context.Background(), func(k string) string {
		switch k {
		case "HTTP_ADDR":
			return "127.0.0.1:0"
		case "DATABASE_URL":
			return pgtest.URL(t)
		}
		return ""
	}, func(string) { listened = true })
	if err == nil || !strings.Contains(err.Error(), "KAFKA_BROKERS") || listened {
		t.Fatalf("error = %v, listened = %v", err, listened)
	}
}

// The relay is wired: a request that schedules a shift ends as a CloudEvent on the integration
// topic, with no help from the test.
func TestAScheduledShiftReachesTheTopicThroughTheWiredRelay(t *testing.T) {
	b := boot(t, pgtest.EmptyURL(t), nil)
	mark := kafkatest.EndOffset(t, events.TopicEvents)
	if code, _, body := b.call("POST", "/sites/WH1/shift-patterns", "def-1", dayBody); code != 201 {
		t.Fatalf("define = %d %s", code, body)
	}
	code, _, body := b.call("POST", "/sites/WH1/shift-patterns/DAY/schedulings", "range-1", `{"from":"2027-03-01","to":"2027-03-01"}`)
	if code != 201 {
		t.Fatalf("schedule = %d %s", code, body)
	}
	id := asMap(t, body)["created"].([]any)[0].(map[string]any)["scheduled_shift_id"].(string)
	msgs := kafkatest.ReadFrom(t, events.TopicEvents, mark, 1, 60*time.Second)
	var env struct {
		Type    string `json:"type"`
		Subject string `json:"subject"`
	}
	if err := json.Unmarshal(msgs[0].Value, &env); err != nil {
		t.Fatal(err)
	}
	if msgs[0].Key != id || env.Subject != id || env.Type != "com.warehouse.wms.workforce-scheduling.shift.ShiftScheduled" {
		t.Fatalf("message key %q type %q subject %q, want the shift %s", msgs[0].Key, env.Type, env.Subject, id)
	}
}

// Readiness answers for Postgres only: a Kafka that cannot be reached must not take the API out of
// service, because the outbox keeps the events until the broker is back.
func TestReadinessDoesNotLookAtKafka(t *testing.T) {
	b := boot(t, pgtest.URL(t), map[string]string{"KAFKA_BROKERS": "127.0.0.1:1"})
	if code, _, body := b.call("GET", "/readyz", "", ""); code != 200 {
		t.Fatalf("readyz with an unreachable broker = %d %s", code, body)
	}
	if code, _, body := b.call("POST", "/sites/WH1/shift-patterns", "def-1", dayBody); code != 201 {
		t.Fatalf("a request with the broker unreachable = %d %s", code, body)
	}
}

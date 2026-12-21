package main

import (
	"strings"
	"testing"
	"time"
)

// A missing or blank KAFKA_BROKERS is a boot error that names it: the service never boots "healthy"
// without a broker to publish to.
func TestKafkaBrokersAreRequired(t *testing.T) {
	for _, raw := range []string{"", " ", " , "} {
		_, err := loadConfig(env(map[string]string{"DATABASE_URL": "postgres://db", "KAFKA_BROKERS": raw}))
		if err == nil || !strings.Contains(err.Error(), "KAFKA_BROKERS") {
			t.Fatalf("KAFKA_BROKERS=%q: error = %v, want it named", raw, err)
		}
	}
}

// Every outbox variable accepts its documented range and refuses the values just outside it, with
// an error that names the variable.
func TestOutboxVariableBounds(t *testing.T) {
	cases := map[string]map[string]bool{
		"OUTBOX_RELAY_INTERVAL": {"": true, "1ms": true, "500ms": true, "1m": true, "1m1s": false, "0s": false, "0": false, "-1s": false, "5": false, "x": false},
		"OUTBOX_BATCH_SIZE":     {"": true, "1": true, "100": true, "1000": true, "1001": false, "0": false, "-1": false, "1.5": false, "x": false},
		"OUTBOX_MAX_ATTEMPTS":   {"": true, "0": true, "1": true, "20": true, "1048576": true, "1048577": false, "-1": false, "1.5": false, "x": false},
		"OUTBOX_RETENTION":      {"": true, "1s": true, "168h": true, "8760h": true, "8760h1s": false, "0s": false, "-1h": false, "7d": false, "x": false},
	}
	for name, values := range cases {
		for raw, ok := range values {
			_, err := loadConfig(env(map[string]string{"DATABASE_URL": "postgres://db", "KAFKA_BROKERS": "k:9092", name: raw}))
			if (err == nil) != ok {
				t.Errorf("%s=%q: error = %v, ok want %v", name, raw, err, ok)
			}
			if err != nil && !strings.Contains(err.Error(), name) {
				t.Errorf("%s=%q: error %q does not name the variable", name, raw, err)
			}
		}
	}
}

func TestOutboxDefaults(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"DATABASE_URL": "postgres://db", "KAFKA_BROKERS": "k:9092"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.relayInterval != 500*time.Millisecond || cfg.relayBatch != 100 || cfg.maxAttempts != 20 || cfg.retention != 168*time.Hour {
		t.Fatalf("defaults = %v %d %d %v", cfg.relayInterval, cfg.relayBatch, cfg.maxAttempts, cfg.retention)
	}
}

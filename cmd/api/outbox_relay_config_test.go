package main

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
)

type nopObserver struct{}

func (nopObserver) OutboxPublished(int) {}
func (nopObserver) OutboxFailed()       {}
func (nopObserver) OutboxRelayPass()    {}

// Every outbox variable that shapes the relay reaches it: a relay built from a configuration
// loaded from the environment exactly those values, none of the defaults.
func TestTheRelayIsBuiltFromTheEnvironmentValues(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{
		"DATABASE_URL": "postgres://db", "KAFKA_BROKERS": "k:9092",
		"OUTBOX_RELAY_INTERVAL": "250ms", "OUTBOX_BATCH_SIZE": "7", "OUTBOX_MAX_ATTEMPTS": "3",
	}))
	if err != nil {
		t.Fatal(err)
	}
	obs := nopObserver{}
	r := newOutboxRelay(nil, nil, nil, cfg, obs)
	if r.Interval() != 250*time.Millisecond || r.BatchSize() != 7 || r.MaxAttempts() != 3 || r.Observer() != postgres.RelayObserver(obs) {
		t.Fatalf("relay = interval %v batch %d cap %d observer %v, want 250ms, 7, 3 and the observer given", r.Interval(), r.BatchSize(), r.MaxAttempts(), r.Observer())
	}
}

// With nothing set the relay gets the documented defaults, and 0 attempts stays unlimited.
func TestTheRelayDefaultsAndTheUnlimitedCap(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"DATABASE_URL": "postgres://db", "KAFKA_BROKERS": "k:9092", "OUTBOX_MAX_ATTEMPTS": "0"}))
	if err != nil {
		t.Fatal(err)
	}
	r := newOutboxRelay(nil, nil, nil, cfg, nil)
	if r.Interval() != 500*time.Millisecond || r.BatchSize() != 100 || r.MaxAttempts() != 0 {
		t.Fatalf("relay = interval %v batch %d cap %d, want 500ms, 100, 0", r.Interval(), r.BatchSize(), r.MaxAttempts())
	}
}

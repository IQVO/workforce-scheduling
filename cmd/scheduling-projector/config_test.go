package main

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestTheProjectorNeedsItsDatabaseItsBrokersAndItsGroupAndNamesEveryOneMissing(t *testing.T) {
	_, err := loadConfig(env(map[string]string{"SHUTDOWN_DRAIN_DELAY": "soon"}))
	if err == nil {
		t.Fatal("an empty environment booted")
	}
	for _, name := range []string{"ANALYTICS_DATABASE_URL", "KAFKA_BROKERS", "ANALYTICS_CONSUMER_GROUP", "SHUTDOWN_DRAIN_DELAY"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the error does not name %s: %v", name, err)
		}
	}
	// a blank group is no group: there is no default to fall back to
	if _, err := loadConfig(env(map[string]string{"ANALYTICS_DATABASE_URL": "postgres://a", "KAFKA_BROKERS": "k:9092", "ANALYTICS_CONSUMER_GROUP": "   "})); err == nil ||
		!strings.Contains(err.Error(), "ANALYTICS_CONSUMER_GROUP") {
		t.Errorf("a blank group = %v, want the refusal naming it", err)
	}
}

func TestTheProjectorDefaultsAndReadsEveryVariable(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"ANALYTICS_DATABASE_URL": "postgres://a", "KAFKA_BROKERS": "k:9092", "ANALYTICS_CONSUMER_GROUP": "g"}))
	if err != nil || cfg.adminAddr != ":8091" || cfg.drainDelay != 5*time.Second || cfg.serviceName != "workforce-scheduling-projector" {
		t.Fatalf("defaults = %+v, %v", cfg, err)
	}
	cfg, err = loadConfig(env(map[string]string{
		"ANALYTICS_DATABASE_URL": "postgres://a", "KAFKA_BROKERS": "a:9092, b:9092", "ANALYTICS_CONSUMER_GROUP": " g ", "ADMIN_ADDR": ":9",
		"SHUTDOWN_DRAIN_DELAY": "0s", "LOG_LEVEL": "debug", "OTEL_SERVICE_NAME": "p", "OTEL_EXPORTER_OTLP_ENDPOINT": "c:4317", "SERVICE_VERSION": "1",
	}))
	if err != nil || !reflect.DeepEqual(cfg.brokers, []string{"a:9092", "b:9092"}) || cfg.group != "g" || cfg.adminAddr != ":9" || cfg.drainDelay != 0 ||
		cfg.logLevel != "debug" || cfg.serviceName != "p" || cfg.otlpEndpoint != "c:4317" || cfg.serviceVersion != "1" {
		t.Fatalf("config = %+v, %v", cfg, err)
	}
}

func TestTheDrainDelayIsBetweenZeroAndFiveMinutes(t *testing.T) {
	base := map[string]string{"ANALYTICS_DATABASE_URL": "postgres://a", "KAFKA_BROKERS": "k:9092", "ANALYTICS_CONSUMER_GROUP": "g"}
	for raw, ok := range map[string]bool{"0s": true, "5m": true, "5m1s": false, "-1s": false, "1": false} {
		base["SHUTDOWN_DRAIN_DELAY"] = raw
		if _, err := loadConfig(env(base)); (err == nil) != ok {
			t.Errorf("drain delay %q: err = %v, want ok=%v", raw, err, ok)
		}
	}
}

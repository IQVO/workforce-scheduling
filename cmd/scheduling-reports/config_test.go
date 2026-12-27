package main

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestTheReportsNeedOnlyTheAnalyticalDatabaseAndNeverKafka(t *testing.T) {
	if _, err := loadConfig(env(nil)); err == nil || !strings.Contains(err.Error(), "ANALYTICS_DATABASE_URL") {
		t.Fatalf("an empty environment = %v, want the refusal naming ANALYTICS_DATABASE_URL", err)
	}
	cfg, err := loadConfig(env(map[string]string{"ANALYTICS_DATABASE_URL": "postgres://a"}))
	if err != nil || cfg.httpAddr != ":8092" || cfg.drainDelay != 5*time.Second || cfg.serviceName != "workforce-scheduling-reports" {
		t.Fatalf("defaults = %+v, %v", cfg, err)
	}
}

func TestTheReportsReadEveryVariableAndRefuseABadDrainDelay(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{
		"ANALYTICS_DATABASE_URL": "postgres://a", "HTTP_ADDR": ":9", "SHUTDOWN_DRAIN_DELAY": "0s", "LOG_LEVEL": "warn", "OTEL_SERVICE_NAME": "r",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "c:4317", "SERVICE_VERSION": "2",
	}))
	if err != nil || cfg.httpAddr != ":9" || cfg.drainDelay != 0 || cfg.logLevel != "warn" || cfg.serviceName != "r" || cfg.otlpEndpoint != "c:4317" || cfg.serviceVersion != "2" {
		t.Fatalf("config = %+v, %v", cfg, err)
	}
	for raw, ok := range map[string]bool{"5m": true, "5m1s": false, "soon": false} {
		_, err := loadConfig(env(map[string]string{"ANALYTICS_DATABASE_URL": "postgres://a", "SHUTDOWN_DRAIN_DELAY": raw}))
		if (err == nil) != ok {
			t.Errorf("drain delay %q: err = %v, want ok=%v", raw, err, ok)
		}
	}
}

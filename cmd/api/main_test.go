package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"DATABASE_URL": "postgres://db"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.httpAddr != ":8080" || cfg.migrationsURL != "postgres://db" || cfg.drainDelay != 5*time.Second || cfg.purgeInterval != time.Hour || cfg.serviceName != "workforce-scheduling" {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestLoadConfigReadsEveryVariable(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{
		"DATABASE_URL": "postgres://db", "MIGRATIONS_DATABASE_URL": "postgres://direct", "HTTP_ADDR": ":9090", "SHUTDOWN_DRAIN_DELAY": "0s",
		"IDEMPOTENCY_PURGE_INTERVAL": "90s",
		"LOG_LEVEL":                  "debug", "OTEL_SERVICE_NAME": "ws", "OTEL_EXPORTER_OTLP_ENDPOINT": "collector:4317", "SERVICE_VERSION": "1.2.3",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.httpAddr != ":9090" || cfg.migrationsURL != "postgres://direct" || cfg.drainDelay != 0 || cfg.purgeInterval != 90*time.Second || cfg.logLevel != "debug" ||
		cfg.serviceName != "ws" || cfg.otlpEndpoint != "collector:4317" || cfg.serviceVersion != "1.2.3" {
		t.Fatalf("config = %+v", cfg)
	}
}

func TestLoadConfigNamesEveryProblemAtOnce(t *testing.T) {
	_, err := loadConfig(env(map[string]string{"SHUTDOWN_DRAIN_DELAY": "soon", "IDEMPOTENCY_PURGE_INTERVAL": "never"}))
	for _, name := range []string{"DATABASE_URL", "SHUTDOWN_DRAIN_DELAY", "IDEMPOTENCY_PURGE_INTERVAL"} {
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("error = %v, want %s named", err, name)
		}
	}
}

func TestDrainDelayBounds(t *testing.T) {
	for raw, ok := range map[string]bool{"": true, "0s": true, "5s": true, "5m": true, "5m1s": false, "-1s": false, "5": false, "x": false} {
		_, err := parseDrainDelay(raw)
		if (err == nil) != ok {
			t.Errorf("parseDrainDelay(%q) = %v, ok %v", raw, err, ok)
		}
	}
}

func TestPurgeIntervalBounds(t *testing.T) {
	for raw, ok := range map[string]bool{"": true, "1ms": true, "1h": true, "24h": true, "24h1s": false, "0s": false, "0": false, "-1h": false, "1": false, "x": false} {
		d, err := parsePurgeInterval(raw)
		if (err == nil) != ok {
			t.Errorf("parsePurgeInterval(%q) = %v, %v; ok want %v", raw, d, err, ok)
		}
	}
	if d, _ := parsePurgeInterval(""); d != time.Hour {
		t.Errorf("default purge interval = %v, want 1h", d)
	}
}

func TestNewLoggerLevels(t *testing.T) {
	ctx := context.Background()
	if !newLogger("debug").Enabled(ctx, -4) || newLogger("error").Enabled(ctx, 0) || !newLogger("").Enabled(ctx, 0) || newLogger("warning").Enabled(ctx, 0) {
		t.Fatal("log levels are wrong")
	}
}

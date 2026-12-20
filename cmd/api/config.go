package main

import (
	"errors"
	"fmt"
	"time"
)

// Environment variable names.
const (
	envDatabaseURL   = "DATABASE_URL"
	envMigrationsURL = "MIGRATIONS_DATABASE_URL"
	envHTTPAddr      = "HTTP_ADDR"
	envDrainDelay    = "SHUTDOWN_DRAIN_DELAY"
	envPurgeInterval = "IDEMPOTENCY_PURGE_INTERVAL"
	envLogLevel      = "LOG_LEVEL"
	envServiceName   = "OTEL_SERVICE_NAME"
	envOTLPEndpoint  = "OTEL_EXPORTER_OTLP_ENDPOINT"
	envVersion       = "SERVICE_VERSION"

	defaultHTTPAddr    = ":8080"
	defaultDrainDelay  = 5 * time.Second
	defaultServiceName = "workforce-scheduling"
	maxDrainDelay      = 5 * time.Minute

	defaultPurgeInterval = time.Hour
	maxPurgeInterval     = 24 * time.Hour
)

// config is the API's boot configuration.
type config struct {
	httpAddr       string
	databaseURL    string
	migrationsURL  string
	logLevel       string
	drainDelay     time.Duration
	purgeInterval  time.Duration
	serviceName    string
	otlpEndpoint   string
	serviceVersion string
}

// loadConfig reads the environment. There is no in-memory mode: a missing DATABASE_URL, or a
// SHUTDOWN_DRAIN_DELAY that is not a duration between 0 and five minutes, or an
// IDEMPOTENCY_PURGE_INTERVAL that is not one above 0 and up to 24 hours, is a boot error naming the
// variable, raised before the listener binds and listing every problem at once.
func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		httpAddr:       orDefault(getenv(envHTTPAddr), defaultHTTPAddr),
		databaseURL:    getenv(envDatabaseURL),
		migrationsURL:  getenv(envMigrationsURL),
		logLevel:       getenv(envLogLevel),
		serviceName:    orDefault(getenv(envServiceName), defaultServiceName),
		otlpEndpoint:   getenv(envOTLPEndpoint),
		serviceVersion: getenv(envVersion),
	}
	var errs []error
	if cfg.databaseURL == "" {
		errs = append(errs, fmt.Errorf("%s is required: the Postgres URL (there is no in-memory mode)", envDatabaseURL))
	}
	var err error
	if cfg.drainDelay, err = parseDrainDelay(getenv(envDrainDelay)); err != nil {
		errs = append(errs, err)
	}
	if cfg.purgeInterval, err = parsePurgeInterval(getenv(envPurgeInterval)); err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return config{}, err
	}
	if cfg.migrationsURL == "" {
		cfg.migrationsURL = cfg.databaseURL
	}
	return cfg, nil
}

func parseDrainDelay(raw string) (time.Duration, error) {
	if raw == "" {
		return defaultDrainDelay, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 || d > maxDrainDelay {
		return 0, fmt.Errorf("%s must be a Go duration between 0s and %s, got %q", envDrainDelay, maxDrainDelay, raw)
	}
	return d, nil
}

func parsePurgeInterval(raw string) (time.Duration, error) {
	if raw == "" {
		return defaultPurgeInterval, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 || d > maxPurgeInterval {
		return 0, fmt.Errorf("%s must be a Go duration above 0s and at most %s, got %q", envPurgeInterval, maxPurgeInterval, raw)
	}
	return d, nil
}

func orDefault(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

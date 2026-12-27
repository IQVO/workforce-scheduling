package main

import (
	"errors"
	"fmt"
	"time"
)

// Environment variable names.
const (
	envAnalyticsURL = "ANALYTICS_DATABASE_URL"
	envHTTPAddr     = "HTTP_ADDR"
	envDrainDelay   = "SHUTDOWN_DRAIN_DELAY"
	envLogLevel     = "LOG_LEVEL"
	envServiceName  = "OTEL_SERVICE_NAME"
	envOTLP         = "OTEL_EXPORTER_OTLP_ENDPOINT"
	envVersion      = "SERVICE_VERSION"

	defaultHTTPAddr    = ":8092"
	defaultDrainDelay  = 5 * time.Second
	maxDrainDelay      = 5 * time.Minute
	defaultServiceName = "workforce-scheduling-reports"
)

// config is the validated environment of the reports process.
type config struct {
	analyticsURL   string
	httpAddr       string
	drainDelay     time.Duration
	logLevel       string
	serviceName    string
	otlpEndpoint   string
	serviceVersion string
}

// loadConfig reads and validates the environment through getenv. The reports process reads only the analytical database and
// has no Kafka: a missing ANALYTICS_DATABASE_URL, or a SHUTDOWN_DRAIN_DELAY outside 0s to 5m, is a boot error naming the
// variable, raised before the listener binds.
func loadConfig(getenv func(string) string) (config, error) {
	c := config{
		analyticsURL:   getenv(envAnalyticsURL),
		httpAddr:       orDefault(getenv(envHTTPAddr), defaultHTTPAddr),
		logLevel:       getenv(envLogLevel),
		serviceName:    orDefault(getenv(envServiceName), defaultServiceName),
		otlpEndpoint:   getenv(envOTLP),
		serviceVersion: getenv(envVersion),
	}
	var errs []error
	if c.analyticsURL == "" {
		errs = append(errs, fmt.Errorf("%s is required: the reports read only the analytical database", envAnalyticsURL))
	}
	var err error
	if c.drainDelay, err = parseDrainDelay(getenv(envDrainDelay)); err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return config{}, err
	}
	return c, nil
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

func orDefault(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

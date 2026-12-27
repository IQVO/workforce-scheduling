package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	outboundkafka "github.com/claudioed/workforce-scheduling/internal/adapters/outbound/kafka"
)

// Environment variable names.
const (
	envAnalyticsURL = "ANALYTICS_DATABASE_URL"
	envBrokers      = "KAFKA_BROKERS"
	envGroup        = "ANALYTICS_CONSUMER_GROUP"
	envAdminAddr    = "ADMIN_ADDR"
	envDrainDelay   = "SHUTDOWN_DRAIN_DELAY"
	envLogLevel     = "LOG_LEVEL"
	envServiceName  = "OTEL_SERVICE_NAME"
	envOTLP         = "OTEL_EXPORTER_OTLP_ENDPOINT"
	envVersion      = "SERVICE_VERSION"

	defaultAdminAddr   = ":8091"
	defaultDrainDelay  = 5 * time.Second
	maxDrainDelay      = 5 * time.Minute
	defaultServiceName = "workforce-scheduling-projector"
)

// config is the validated environment of the projector.
type config struct {
	analyticsURL   string
	brokers        []string
	group          string
	adminAddr      string
	drainDelay     time.Duration
	logLevel       string
	serviceName    string
	otlpEndpoint   string
	serviceVersion string
}

// loadConfig reads and validates the environment through getenv. The projector writes only to the analytical database and reads
// only from Kafka, with no default behind either, and its consumer group has no default: a group id picked by the code could
// share a committed offset with another deployment. Every problem is reported at once, before any connection is made.
func loadConfig(getenv func(string) string) (config, error) {
	c := config{
		analyticsURL:   getenv(envAnalyticsURL),
		brokers:        outboundkafka.ParseBrokers(getenv(envBrokers)),
		group:          strings.TrimSpace(getenv(envGroup)),
		adminAddr:      orDefault(getenv(envAdminAddr), defaultAdminAddr),
		logLevel:       getenv(envLogLevel),
		serviceName:    orDefault(getenv(envServiceName), defaultServiceName),
		otlpEndpoint:   getenv(envOTLP),
		serviceVersion: getenv(envVersion),
	}
	var errs []error
	if c.analyticsURL == "" {
		errs = append(errs, fmt.Errorf("%s is required: the projector writes only to the analytical database", envAnalyticsURL))
	}
	if len(c.brokers) == 0 {
		errs = append(errs, fmt.Errorf("%s is required: the projector consumes warehouse.workforce-scheduling.events", envBrokers))
	}
	if c.group == "" {
		errs = append(errs, fmt.Errorf("%s is required: a stable Kafka group id for the projector; there is no default", envGroup))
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

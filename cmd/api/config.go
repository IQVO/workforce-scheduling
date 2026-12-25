package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	outboundkafka "github.com/claudioed/workforce-scheduling/internal/adapters/outbound/kafka"
	"github.com/claudioed/workforce-scheduling/internal/application/housekeeping"
	"github.com/claudioed/workforce-scheduling/internal/composition"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// Environment variable names.
const (
	envDatabaseURL   = "DATABASE_URL"
	envMigrationsURL = "MIGRATIONS_DATABASE_URL"
	envHTTPAddr      = "HTTP_ADDR"
	envDrainDelay    = "SHUTDOWN_DRAIN_DELAY"
	envPurgeInterval = "IDEMPOTENCY_PURGE_INTERVAL"
	envLogLevel      = "LOG_LEVEL"
	envKafkaBrokers  = "KAFKA_BROKERS"
	envLabourGroup   = "LABOUR_PLAN_CONSUMER_GROUP"
	envAttendanceGrp = composition.EnvConsumerGroup
	envSweepInterval = "ATTENDANCE_SWEEP_INTERVAL"
	envRelayInterval = "OUTBOX_RELAY_INTERVAL"
	envRelayBatch    = "OUTBOX_BATCH_SIZE"
	envMaxAttempts   = "OUTBOX_MAX_ATTEMPTS"
	envRetention     = "OUTBOX_RETENTION"
	envServiceName   = "OTEL_SERVICE_NAME"
	envOTLPEndpoint  = "OTEL_EXPORTER_OTLP_ENDPOINT"
	envVersion       = "SERVICE_VERSION"

	defaultHTTPAddr    = ":8080"
	defaultDrainDelay  = 5 * time.Second
	defaultServiceName = "workforce-scheduling"
	maxDrainDelay      = 5 * time.Minute

	defaultPurgeInterval = time.Hour
	maxPurgeInterval     = 24 * time.Hour

	defaultRelayInterval = 500 * time.Millisecond
	maxRelayInterval     = time.Minute
	defaultRelayBatch    = 100
	maxRelayBatch        = 1000
	defaultMaxAttempts   = 20
	maxRetention         = 365 * 24 * time.Hour

	defaultSweepInterval = time.Minute
	minSweepInterval     = time.Second
	maxSweepInterval     = 24 * time.Hour
)

// config is the API's boot configuration.
type config struct {
	httpAddr      string
	databaseURL   string
	migrationsURL string
	logLevel      string
	drainDelay    time.Duration
	purgeInterval time.Duration
	kafkaBrokers  []string
	// labourPlanGroup is the consumer group of the labour plan consumer; empty means the consumer is not started.
	labourPlanGroup string
	// attendanceGroup is the consumer group of the attendance consumer; empty means the consumer is not started.
	attendanceGroup string
	// sweepInterval is how often the sweeper judges the no shows; 0 means the sweeper is off.
	sweepInterval time.Duration
	// adherence holds the three tolerances the rows of the adherence are judged by.
	adherence      adherence.Config
	relayInterval  time.Duration
	relayBatch     int
	maxAttempts    int
	retention      time.Duration
	serviceName    string
	otlpEndpoint   string
	serviceVersion string
}

// loadConfig reads the environment. There is no in-memory mode: a missing DATABASE_URL, or a
// SHUTDOWN_DRAIN_DELAY that is not a duration between 0 and five minutes, or an
// IDEMPOTENCY_PURGE_INTERVAL that is not one above 0 and up to 24 hours, a missing KAFKA_BROKERS or an
// outbox variable out of its range is a boot error naming the variable, raised before the listener
// binds and listing every problem at once.
func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		httpAddr:        orDefault(getenv(envHTTPAddr), defaultHTTPAddr),
		databaseURL:     getenv(envDatabaseURL),
		migrationsURL:   getenv(envMigrationsURL),
		logLevel:        getenv(envLogLevel),
		serviceName:     orDefault(getenv(envServiceName), defaultServiceName),
		otlpEndpoint:    getenv(envOTLPEndpoint),
		serviceVersion:  getenv(envVersion),
		labourPlanGroup: strings.TrimSpace(getenv(envLabourGroup)),
		attendanceGroup: strings.TrimSpace(getenv(envAttendanceGrp)),
	}
	var errs []error
	if cfg.databaseURL == "" {
		errs = append(errs, fmt.Errorf("%s is required: the Postgres URL (there is no in-memory mode)", envDatabaseURL))
	}
	if cfg.kafkaBrokers = outboundkafka.ParseBrokers(getenv(envKafkaBrokers)); len(cfg.kafkaBrokers) == 0 {
		errs = append(errs, fmt.Errorf("%s is required: the comma-separated Kafka brokers the outbox relay publishes to", envKafkaBrokers))
	}
	errs = append(errs, cfg.loadOutbox(getenv)...)
	var err error
	if cfg.drainDelay, err = parseDrainDelay(getenv(envDrainDelay)); err != nil {
		errs = append(errs, err)
	}
	if cfg.purgeInterval, err = parsePurgeInterval(getenv(envPurgeInterval)); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, cfg.loadAdherence(getenv)...)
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

// loadOutbox reads the relay and retention variables, each with its default, and returns every
// problem it finds.
func (cfg *config) loadOutbox(getenv func(string) string) []error {
	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	var err error
	cfg.relayInterval, err = parseBoundedDuration(envRelayInterval, getenv(envRelayInterval), defaultRelayInterval, maxRelayInterval)
	add(err)
	cfg.relayBatch, err = parseIntInRange(envRelayBatch, getenv(envRelayBatch), defaultRelayBatch, 1, maxRelayBatch)
	add(err)
	cfg.maxAttempts, err = parseIntInRange(envMaxAttempts, getenv(envMaxAttempts), defaultMaxAttempts, 0, 1<<20)
	add(err)
	cfg.retention, err = parseBoundedDuration(envRetention, getenv(envRetention), housekeeping.DefaultOutboxRetention, maxRetention)
	add(err)
	return errs
}

// parseBoundedDuration reads a Go duration above zero and at most limit; empty is fallback.
func parseBoundedDuration(name, raw string, fallback, limit time.Duration) (time.Duration, error) {
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 || d > limit {
		return 0, fmt.Errorf("%s must be a Go duration above 0s and at most %s, got %q", name, limit, raw)
	}
	return d, nil
}

// parseIntInRange reads an integer between lo and hi; empty is fallback.
func parseIntInRange(name, raw string, fallback, lo, hi int) (int, error) {
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%s must be a whole number from %d to %d, got %q", name, lo, hi, raw)
	}
	return n, nil
}

// loadAdherence reads the three tolerances (internal/composition, shared with cmd/mcp), the interval of the sweeper
// (default 1m, up to 24h, 0 = off) and returns every problem it finds.
func (cfg *config) loadAdherence(getenv func(string) string) []error {
	var errs []error
	var err error
	if cfg.adherence, err = composition.AdherenceConfig(getenv); err != nil {
		errs = append(errs, err)
	}
	cfg.sweepInterval = defaultSweepInterval
	if raw := getenv(envSweepInterval); raw != "" {
		d, perr := time.ParseDuration(raw)
		if perr != nil || d < 0 || (d > 0 && d < minSweepInterval) || d > maxSweepInterval {
			errs = append(errs, fmt.Errorf("%s must be 0s (the sweeper is off) or a Go duration from %s to %s, got %q", envSweepInterval, minSweepInterval, maxSweepInterval, raw))
		} else {
			cfg.sweepInterval = d
		}
	}
	return errs
}

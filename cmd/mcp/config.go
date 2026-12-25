package main

import (
	"errors"
	"fmt"

	"github.com/claudioed/workforce-scheduling/internal/composition"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// Environment variable names.
const (
	envDatabaseURL   = "DATABASE_URL"
	envMigrationsURL = "MIGRATIONS_DATABASE_URL"
	envMCPAddr       = "MCP_ADDR"
	envLogLevel      = "LOG_LEVEL"
	envServiceName   = "OTEL_SERVICE_NAME"
	envOTLPEndpoint  = "OTEL_EXPORTER_OTLP_ENDPOINT"
	envVersion       = "SERVICE_VERSION"

	defaultMCPAddr     = ":8090"
	defaultServiceName = "workforce-scheduling-mcp"
)

// config is the MCP server's boot configuration. It holds no Kafka setting: this binary only inserts outbox rows, and the
// relay cmd/api runs publishes them (docs/adr/0015).
type config struct {
	mcpAddr        string
	databaseURL    string
	migrationsURL  string
	logLevel       string
	serviceName    string
	otlpEndpoint   string
	serviceVersion string
	// adherence is what the rows of the adherence are judged by: a publication through MCP creates them. It holds the three
	// tolerances and, from ATTENDANCE_CONSUMER_GROUP (read for nothing else: this binary starts no consumer), whether the
	// facts of the floor are collected, so that it never judges a no show where cmd/api would not.
	adherence adherence.Config
}

// loadConfig reads the environment. There is no in-memory mode: a missing DATABASE_URL is a boot error naming it, raised
// before telemetry, any connection and the listener.
func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		mcpAddr:        orDefault(getenv(envMCPAddr), defaultMCPAddr),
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
	if cfg.adherence, err = composition.AdherenceConfig(getenv); err != nil {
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

func orDefault(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

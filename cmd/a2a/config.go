package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Environment variable names.
const (
	envDatabaseURL   = "DATABASE_URL"
	envMigrationsURL = "MIGRATIONS_DATABASE_URL"
	envA2AAddr       = "A2A_ADDR"
	envA2AAgentURL   = "A2A_AGENT_URL"
	envLogLevel      = "LOG_LEVEL"
	envServiceName   = "OTEL_SERVICE_NAME"
	envOTLPEndpoint  = "OTEL_EXPORTER_OTLP_ENDPOINT"
	envVersion       = "SERVICE_VERSION"

	defaultA2AAddr     = ":8093"
	defaultServiceName = "workforce-scheduling-a2a"
)

// agentVersion is the version on the Agent Card: the version of the contract of the skills, which changes with them.
const agentVersion = "1.0.0"

// config is the A2A agent's boot configuration. It holds no Kafka setting and no adherence setting: the agent reads and writes
// nothing, so it publishes nothing and judges nothing (docs/adr/0022).
type config struct {
	a2aAddr        string
	agentURL       string
	databaseURL    string
	migrationsURL  string
	logLevel       string
	serviceName    string
	otlpEndpoint   string
	serviceVersion string
}

// loadConfig reads the environment. There is no in-memory mode and no default for the public URL: a missing DATABASE_URL or
// A2A_AGENT_URL is a boot error naming it, raised before telemetry, any connection and the listener.
func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		a2aAddr:        orDefault(getenv(envA2AAddr), defaultA2AAddr),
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
	if cfg.agentURL, err = parseAgentURL(getenv(envA2AAgentURL)); err != nil {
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

// parseAgentURL requires A2A_AGENT_URL: the Agent Card advertises it, so it must be an absolute http(s) URL a delegating agent
// can dial, and never a local address (a card that points at localhost silently misleads every client). There is no default.
func parseAgentURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("%s is required: the Agent Card must advertise the public absolute http(s) URL of this agent's JSON-RPC endpoint", envA2AAgentURL)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", fmt.Errorf("%s is not an absolute http(s) URL", envA2AAgentURL)
	}
	if isLocal(u.Hostname()) {
		return "", fmt.Errorf("%s names a local address: the card must advertise the URL other contexts reach this agent at", envA2AAgentURL)
	}
	return raw, nil
}

// isLocal reports whether host is a name or an address that only means something on the machine that reads it.
func isLocal(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

func orDefault(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

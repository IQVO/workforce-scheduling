package composition

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
)

// NewLogger builds the JSON logger, correlated with the active span; level is debug|info|warn|warning|error and anything
// else is info.
func NewLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(telemetry.WithTraceContext(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})))
}

// StartTelemetry brings OpenTelemetry up and returns the flush func to defer. Export is non-blocking: an unreachable
// Collector costs telemetry, never availability (the deployment environment comes from ENVIRONMENT, read by
// telemetry.Setup). It runs before any router is built: the request-duration histogram binds the global MeterProvider at
// construction.
func StartTelemetry(logger *slog.Logger, serviceName, serviceVersion, otlpEndpoint string) (func(), error) {
	shutdown, err := telemetry.Setup(context.Background(), serviceName, serviceVersion, otlpEndpoint)
	if err != nil {
		return nil, fmt.Errorf("telemetry: %w", err)
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdown(ctx); err != nil {
			logger.Warn("telemetry flush failed on shutdown", "error", err)
		}
	}, nil
}

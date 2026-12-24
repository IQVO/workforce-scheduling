// Command api is workforce-scheduling's composition root: it wires the environment into the real
// adapters (Postgres through pgx), the adapters into the use cases and the use cases into the REST
// router. There is no in-memory mode: Postgres is the only runtime.
//
// Environment:
//
//	DATABASE_URL                 Postgres DSN (REQUIRED)
//	MIGRATIONS_DATABASE_URL      direct DSN for the boot migrations (default DATABASE_URL)
//	HTTP_ADDR                    listen address (default :8080)
//	SHUTDOWN_DRAIN_DELAY         wait after /readyz flips to 503 before closing (default 5s, 0s to 5m)
//	IDEMPOTENCY_PURGE_INTERVAL   how often expired Idempotency-Key answers and old published outbox rows are purged (default 1h, up to 24h)
//	KAFKA_BROKERS                comma-separated brokers the outbox relay publishes to (REQUIRED)
//	OUTBOX_RELAY_INTERVAL        wait between relay passes that found nothing (default 500ms, up to 1m)
//	OUTBOX_BATCH_SIZE            rows one relay pass claims (default 100, 1 to 1000)
//	OUTBOX_MAX_ATTEMPTS          failed sends before a row is no longer claimed (default 20, 0 = unlimited)
//	OUTBOX_RETENTION             how long a published outbox row is kept (default 168h, up to 8760h)
//	LABOUR_PLAN_CONSUMER_GROUP   consumer group of the labour plan consumer (warehouse-planning's LabourPlanCommitted); unset = the consumer is off (ADR 0014)
//	LOG_LEVEL                    debug|info|warn|error (default info)
//	OTEL_SERVICE_NAME            service.name of spans and metrics (default workforce-scheduling)
//	OTEL_EXPORTER_OTLP_ENDPOINT  Collector OTLP/gRPC endpoint, host:port or URL (default localhost:4317)
//	SERVICE_VERSION              service.version of spans and metrics (default dev)
//	ENVIRONMENT                  deployment.environment.name of spans and metrics (default local)
//
// A missing mandatory variable is a boot error naming it, raised before the listener binds. The
// embedded migrations run at boot. GET /readyz is 200 only while Postgres answers a ping (verdict
// cached 3s); on SIGTERM it flips to 503 first, the process waits the drain delay, drains HTTP, stops
// the labour plan consumer (the message in flight is applied or left uncommitted), the relay (it finishes the send in flight), the Kafka writer and the purge loops and closes the pool last. The
// domain events a command raises are written to the transactional outbox in the same transaction as the write
// and published by the relay (ADR 0009); /readyz does not look at Kafka.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
)

// shutdownTimeout bounds the HTTP server's graceful drain.
const shutdownTimeout = 10 * time.Second

func main() { os.Exit(realMain()) }

// realMain is main with a return code, so deferred cleanups run before the exit.
func realMain() int {
	if err := run(context.Background()); err != nil {
		newLogger("info").Error("workforce-scheduling api exited with error", "error", err)
		return 1
	}
	return 0
}

// run boots the service from the process environment and serves until SIGINT/SIGTERM or until ctx
// is cancelled. A clean stop returns nil.
func run(ctx context.Context) error { return runWith(ctx, os.Getenv, nil) }

// runWith is run with the environment and a listen hook injected: onListen, when set, receives the
// bound address once the listener is up (a test binds ":0").
func runWith(ctx context.Context, getenv func(string) string, onListen func(addr string)) error {
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	logger := newLogger(cfg.logLevel)
	slog.SetDefault(logger)
	stopTelemetry, err := startTelemetry(logger, cfg)
	if err != nil {
		return err
	}
	defer stopTelemetry()

	app, err := wire(ctx, cfg, logger)
	if err != nil {
		return err
	}
	// Deferred calls run last-in first-out: the relay stops claiming and finishes the send in flight,
	// the Kafka writer closes, the purges finish their pass, and only then the pool closes; all of it
	// comes after the HTTP drain that serveUntilDone does.
	defer stopBackgroundThenClosePool(app.backgroundStops(ctx, cfg), app.pool.Close)

	ln, err := net.Listen("tcp", cfg.httpAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.httpAddr, err)
	}
	if onListen != nil {
		onListen(ln.Addr().String())
	}
	return serveUntilDone(ctx, logger, app.server, ln, app.readiness, cfg.drainDelay)
}

// serveUntilDone serves httpServer on ln until ctx is cancelled, SIGINT or SIGTERM arrives, or the
// listener fails, then shuts down in the fleet order: (1) /readyz flips to 503, (2) wait the drain
// delay, (3) drain HTTP; the caller's deferred stop of the purge loop and close of the pool run
// after all of it.
func serveUntilDone(ctx context.Context, logger *slog.Logger, httpServer *http.Server, ln net.Listener, readiness *inboundhttp.Readiness, drainDelay time.Duration) error {
	errCh := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", ln.Addr().String())
		if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-errCh:
		return err
	case <-sigCtx.Done():
	}
	readiness.SetNotReady()
	if drainDelay > 0 {
		logger.Info("shutdown: readiness flipped to not-ready; waiting for traffic to drain", "drain_delay", drainDelay.String())
		time.Sleep(drainDelay)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return httpServer.Shutdown(shutdownCtx)
}

// startTelemetry brings OpenTelemetry up and returns the flush func to defer. Export is
// non-blocking: an unreachable Collector costs telemetry, never availability (the
// deployment environment comes from ENVIRONMENT, read by telemetry.Setup). It runs before the
// router is built: the request-duration histogram binds the global MeterProvider at construction.
func startTelemetry(logger *slog.Logger, cfg config) (func(), error) {
	shutdown, err := telemetry.Setup(context.Background(), cfg.serviceName, cfg.serviceVersion, cfg.otlpEndpoint)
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

// newLogger builds the JSON logger, correlated with the active span; LOG_LEVEL debug|info|warn|warning|error.
func newLogger(level string) *slog.Logger {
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

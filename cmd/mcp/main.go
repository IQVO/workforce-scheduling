// Command mcp is workforce-scheduling's MCP composition root: it wires the environment into the real adapters (Postgres
// through pgx), the adapters into the SAME use cases cmd/api runs (internal/composition) and those into the inbound MCP
// adapter, then serves MCP over Streamable HTTP. It is a second, independent deployable beside cmd/api (docs/adr/0015).
//
// Like cmd/api it runs on real Postgres only: there is no in-memory mode. It never starts the outbox relay (only cmd/api
// drains outbox_events onto Kafka) and writes only outbox rows, in the same transaction as the publication, so it has no
// Kafka setting. A missing DATABASE_URL is a boot error naming it, raised before telemetry, any connection and the
// listener. There is no auth of any kind (fleet-wide revert 2026-09-11).
//
// Environment:
//
//	DATABASE_URL                 Postgres DSN (REQUIRED)
//	MIGRATIONS_DATABASE_URL      direct DSN for the boot migrations (default DATABASE_URL)
//	MCP_ADDR                     listen address (default :8090)
//	LOG_LEVEL                    debug|info|warn|error (default info)
//	OTEL_SERVICE_NAME            service.name of spans and metrics (default workforce-scheduling-mcp)
//	OTEL_EXPORTER_OTLP_ENDPOINT  Collector OTLP/gRPC endpoint, host:port or URL (default localhost:4317)
//	SERVICE_VERSION              service.version of spans and metrics (default dev)
//	ENVIRONMENT                  deployment.environment.name of spans and metrics (default local)
//
// GET /healthz is 200 while the process is up; the MCP handler is mounted at / and /mcp. On SIGTERM the HTTP server drains
// and the pool closes last.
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
	"syscall"
	"time"

	inboundmcp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/mcp"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
	"github.com/claudioed/workforce-scheduling/internal/composition"
)

// Limits of the HTTP server and the time its drain may take.
const (
	readHeaderTimeout = 5 * time.Second
	idleTimeout       = 120 * time.Second
	maxHeaderBytes    = 64 << 10
	shutdownTimeout   = 10 * time.Second
)

func main() { os.Exit(realMain()) }

// realMain is main with a return code, so deferred cleanups run before the exit.
func realMain() int {
	if err := run(context.Background()); err != nil {
		composition.NewLogger("info").Error("workforce-scheduling mcp exited with error", "error", errdesc.Describe(err))
		return 1
	}
	return 0
}

// run boots the server from the process environment and serves until SIGINT/SIGTERM or until ctx is cancelled.
func run(ctx context.Context) error { return runWith(ctx, os.Getenv, nil) }

// runWith is run with the environment and a listen hook injected: onListen, when set, receives the bound address once the
// listener is up (a test binds ":0").
func runWith(ctx context.Context, getenv func(string) string, onListen func(addr string)) error {
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	logger := composition.NewLogger(cfg.logLevel)
	slog.SetDefault(logger)
	stopTelemetry, err := composition.StartTelemetry(logger, cfg.serviceName, cfg.serviceVersion, cfg.otlpEndpoint)
	if err != nil {
		return err
	}
	defer stopTelemetry()

	pool, err := composition.OpenPool(ctx, cfg.databaseURL, cfg.migrationsURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	uc := composition.NewUseCases(pool, cfg.adherence, system.Clock{})
	handler := newRouter(inboundmcp.Handler(inboundmcp.NewServer(buildDeps(uc))), cfg.serviceName)
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: readHeaderTimeout, IdleTimeout: idleTimeout, MaxHeaderBytes: maxHeaderBytes}

	ln, err := net.Listen("tcp", cfg.mcpAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.mcpAddr, err)
	}
	if onListen != nil {
		onListen(ln.Addr().String())
	}
	return serveUntilDone(ctx, logger, srv, ln)
}

// buildDeps hands the MCP adapter the use cases of the shared composition and the idempotency guard over the same store
// and unit of work the REST Idempotency-Key uses.
func buildDeps(uc composition.UseCases) inboundmcp.Deps {
	return inboundmcp.Deps{
		Calendar: uc.Calendar, Profiles: uc.Profiles, Rules: uc.Rules, Schedules: uc.Schedules, Coverage: uc.Coverage,
		Idempotency: inboundmcp.IdempotencyDeps{UoW: uc.UoW, Store: uc.Idempotency, Clock: system.Clock{}},
	}
}

// serveUntilDone serves srv on ln until ctx is cancelled, SIGINT or SIGTERM arrives, or the listener fails, then drains
// HTTP; the caller's deferred close of the pool runs after it.
func serveUntilDone(ctx context.Context, logger *slog.Logger, srv *http.Server, ln net.Listener) error {
	errCh := make(chan error, 1)
	go func() {
		logger.Info("mcp server listening (Streamable HTTP)", "addr", ln.Addr().String())
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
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
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

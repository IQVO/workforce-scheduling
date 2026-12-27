// Command a2a is workforce-scheduling's A2A composition root: it wires the environment into the real adapters (Postgres through
// pgx), the adapters into the SAME use cases cmd/api and cmd/mcp run (internal/composition), the use cases into the read-only
// seam of the inbound A2A adapter, and serves the Agent2Agent JSON-RPC endpoint over HTTP with the Agent Card at
// /.well-known/agent-card.json. It is a third, independent deployable beside cmd/api and cmd/mcp (docs/adr/0022).
//
// The surface is READ-ONLY. Publishing a roster, assigning an associate, deciding time off and answering a flex offer are
// decisions of a person and no skill reaches them: the adapter is handed composition.Reads, whose methods are gets and lists,
// and nothing else of the use cases. The binary never starts the outbox relay, a consumer or the adherence sweeper, never dials
// Kafka and never writes: it has no Kafka setting. It makes no REST, MCP or A2A call to any sibling context. There is no auth
// of any kind (fleet-wide revert 2026-09-11).
//
// Environment:
//
//	A2A_AGENT_URL                public absolute http(s) URL of the JSON-RPC endpoint, advertised on the Agent Card (REQUIRED, never local)
//	DATABASE_URL                 Postgres DSN (REQUIRED)
//	MIGRATIONS_DATABASE_URL      direct DSN for the boot migrations (default DATABASE_URL)
//	A2A_ADDR                     listen address (default :8093)
//	LOG_LEVEL                    debug|info|warn|error (default info)
//	OTEL_SERVICE_NAME            service.name of spans and metrics (default workforce-scheduling-a2a)
//	OTEL_EXPORTER_OTLP_ENDPOINT  Collector OTLP/gRPC endpoint, host:port or URL (default localhost:4317)
//	SERVICE_VERSION              service.version of spans and metrics (default dev)
//	ENVIRONMENT                  deployment.environment.name of spans and metrics (default local)
//
// GET /healthz is 200 while the process is up; the JSON-RPC handler is mounted at / and /a2a. On SIGTERM the HTTP server drains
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

	inbounda2a "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/a2a"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
	"github.com/claudioed/workforce-scheduling/internal/composition"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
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
		composition.NewLogger("info").Error("workforce-scheduling a2a exited with error", "error", errdesc.Describe(err))
		return 1
	}
	return 0
}

// run boots the agent from the process environment and serves until SIGINT/SIGTERM or until ctx is cancelled.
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
	// The adherence settings only matter to the process that judges an absence; this one reads rows and judges none.
	reads := composition.NewReads(composition.NewUseCases(pool, adherence.DefaultConfig(), system.Clock{}))
	card := inbounda2a.Card(inbounda2a.Config{AgentURL: cfg.agentURL, Version: agentVersion})
	handler := newRouter(inbounda2a.Handler(inbounda2a.NewExecutor(inbounda2a.Deps{Reads: reads})), card, cfg.serviceName)
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: readHeaderTimeout, IdleTimeout: idleTimeout, MaxHeaderBytes: maxHeaderBytes}

	ln, err := net.Listen("tcp", cfg.a2aAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.a2aAddr, err)
	}
	if onListen != nil {
		onListen(ln.Addr().String())
	}
	return serveUntilDone(ctx, logger, srv, ln)
}

// serveUntilDone serves srv on ln until ctx is cancelled, SIGINT or SIGTERM arrives, or the listener fails, then drains HTTP;
// the caller's deferred close of the pool runs after it.
func serveUntilDone(ctx context.Context, logger *slog.Logger, srv *http.Server, ln net.Listener) error {
	errCh := make(chan error, 1)
	go func() {
		logger.Info("a2a server listening (JSON-RPC over HTTP)", "addr", ln.Addr().String())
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

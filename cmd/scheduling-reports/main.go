// Command scheduling-reports is the READER of workforce-scheduling's KPI data product (ADR 0021): the read-only reports API of
// apis/openapi-reports.yaml over the ANALYTICAL database, through a pool whose every connection is read-only. It has no Kafka and
// writes nothing; cmd/scheduling-projector is the only writer.
//
// Environment:
//
//	ANALYTICS_DATABASE_URL       Postgres DSN of the analytical database (REQUIRED; a read-only role is advised)
//	HTTP_ADDR                    listen address (default :8092)
//	SHUTDOWN_DRAIN_DELAY         wait after /readyz flips to 503 before closing (default 5s, 0s to 5m)
//	LOG_LEVEL                    debug|info|warn|error (default info)
//	OTEL_SERVICE_NAME            service.name of spans and metrics (default workforce-scheduling-reports)
//	OTEL_EXPORTER_OTLP_ENDPOINT  Collector OTLP/gRPC endpoint (default localhost:4317)
//	SERVICE_VERSION              service.version of spans and metrics (default dev)
//
// The schema is the projector's: the reports process never migrates. GET /readyz is 200 only while the database answers a ping;
// on SIGTERM it flips to 503 first, waits the drain delay, drains HTTP and closes the pool last.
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
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/composition"
)

// Limits of the HTTP server: a report is a bounded GET, so the reads are short.
const (
	shutdownTimeout   = 10 * time.Second
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 30 * time.Second
	idleTimeout       = 120 * time.Second
	maxHeaderBytes    = 64 << 10
)

func main() { os.Exit(realMain()) }

func realMain() int {
	if err := run(context.Background()); err != nil {
		line := strings.ReplaceAll(strings.ReplaceAll(errdesc.Describe(err), "\r", ""), "\n", "")
		composition.NewLogger("info").Error("scheduling-reports exited with error", "error", line)
		return 1
	}
	return 0
}

func run(ctx context.Context) error { return runWith(ctx, os.Getenv, nil, system.Clock{}) }

// runWith is run with the environment, a listen hook and the clock the lag and the adherence read injected.
func runWith(ctx context.Context, getenv func(string) string, onListen func(addr string), clock ports.Clock) error {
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

	pool, err := analyticsstore.NewReadOnlyPool(ctx, cfg.analyticsURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	metrics, err := telemetry.NewKPIMetrics()
	if err != nil {
		return fmt.Errorf("metrics: %w", err)
	}
	readiness := inboundhttp.NewReadiness(0, 0, inboundhttp.Dependency{Name: "analytical-postgres", Check: pool.Ping})
	handler := inboundhttp.NewReportsRouter(&inboundhttp.ReportsServer{
		Reports:   &usecases.KPIReports{Reader: analyticsstore.NewReader(pool), Clock: clock},
		Readiness: readiness, Metrics: metrics.Handler(), Observe: metrics.ObserveHTTP, Logger: logger, ServiceName: cfg.serviceName,
	})
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: readHeaderTimeout, ReadTimeout: readTimeout, IdleTimeout: idleTimeout, MaxHeaderBytes: maxHeaderBytes}

	ln, err := net.Listen("tcp", cfg.httpAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.httpAddr, err)
	}
	if onListen != nil {
		onListen(ln.Addr().String())
	}
	errCh := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", ln.Addr().String())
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
	readiness.SetNotReady()
	if cfg.drainDelay > 0 {
		logger.Info("shutdown: readiness flipped to not-ready; waiting for traffic to drain", "drain_delay", cfg.drainDelay.String())
		time.Sleep(cfg.drainDelay)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

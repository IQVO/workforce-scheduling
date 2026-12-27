// Command scheduling-projector is the WRITER of workforce-scheduling's KPI data product (ADR 0021). It consumes this service's
// own topic, warehouse.workforce-scheduling.events, and folds each event into the projection tables of the ANALYTICAL database,
// one transaction per event: the claim of the CloudEvents id and the version-guarded write of its fact commit together. It is the
// only writer of that database and serves no report: cmd/scheduling-reports reads it. The tables are disposable: to rebuild them,
// stop the projector, empty the database (or drop its schema) and start it under a new consumer group id, or reset the offsets of
// the group to 0; the replay produces the same figures (docs/before-first-release.md).
//
// Environment:
//
//	ANALYTICS_DATABASE_URL       Postgres DSN of the analytical database (REQUIRED)
//	KAFKA_BROKERS                comma-separated brokers (REQUIRED)
//	ANALYTICS_CONSUMER_GROUP     Kafka consumer group of the projector (REQUIRED, no default)
//	ADMIN_ADDR                   listen address of /healthz, /readyz and /metrics (default :8091)
//	SHUTDOWN_DRAIN_DELAY         wait after /readyz flips to 503 before stopping (default 5s, 0s to 5m)
//	LOG_LEVEL                    debug|info|warn|error (default info)
//	OTEL_SERVICE_NAME            service.name of spans and metrics (default workforce-scheduling-projector)
//	OTEL_EXPORTER_OTLP_ENDPOINT  Collector OTLP/gRPC endpoint (default localhost:4317)
//	SERVICE_VERSION              service.version of spans and metrics (default dev)
//
// A missing mandatory variable is a boot error naming it. The analytical migrations run at boot. A consumer that ends on its own
// (a commit or a dead-letter write failed) ends the process with a non-zero code, so the pod restarts and resumes from its committed
// offset instead of staying Ready over a projection that has stopped moving.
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

	"github.com/jackc/pgx/v5/pgxpool"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	inboundkafka "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/kafka"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/composition"
)

const shutdownTimeout = 10 * time.Second

// errConsumerStopped marks a consumer loop that ended without a request to stop: run returns it, so main exits non-zero.
var errConsumerStopped = errors.New("kpi consumer stopped")

func main() { os.Exit(realMain()) }

func realMain() int {
	if err := run(context.Background()); err != nil {
		composition.NewLogger("info").Error("scheduling-projector exited with error", "error", boundLine(errdesc.Describe(err)))
		return 1
	}
	return 0
}

// boundLine strips the line breaks of a text before it is logged.
func boundLine(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", "") }

func run(ctx context.Context) error { return runWith(ctx, os.Getenv, nil) }

// app is what the projector is made of once its database is migrated and open.
type app struct {
	pool      *pgxpool.Pool
	metrics   *telemetry.KPIMetrics
	consumer  *inboundkafka.KPIConsumer
	readiness *inboundhttp.Readiness
}

// assemble migrates the analytical database, opens the writer pool and builds the consumer over it. The caller closes the pool.
func assemble(ctx context.Context, cfg config, logger *slog.Logger) (*app, error) {
	if err := analyticsstore.Migrate(cfg.analyticsURL); err != nil {
		return nil, fmt.Errorf("analytical migrations: %w", err)
	}
	pool, err := analyticsstore.NewPool(ctx, cfg.analyticsURL)
	if err != nil {
		return nil, err
	}
	metrics, err := telemetry.NewKPIMetrics()
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("metrics: %w", err)
	}
	apply := &usecases.ProjectKPI{Store: analyticsstore.NewProjection(pool)}
	return &app{
		pool: pool, metrics: metrics,
		consumer:  inboundkafka.NewKPIConsumer(cfg.brokers, inboundkafka.KPITopic, cfg.group, apply, metrics, logger),
		readiness: inboundhttp.NewReadiness(0, 0, inboundhttp.Dependency{Name: "analytical-postgres", Check: pool.Ping}),
	}, nil
}

// runWith is run with the environment and a listen hook injected: onListen receives the bound address of the admin server once it
// is up (a test binds ":0").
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
	a, err := assemble(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer a.pool.Close()

	ln, err := net.Listen("tcp", cfg.adminAddr)
	if err != nil {
		_ = a.consumer.Close()
		return fmt.Errorf("listen on %s: %w", cfg.adminAddr, err)
	}
	if onListen != nil {
		onListen(ln.Addr().String())
	}
	srv := newAdminServer(a.readiness, a.metrics)
	srvErr := make(chan error, 1)
	go func() {
		logger.Info("projector admin server listening", "addr", ln.Addr().String())
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			srvErr <- err
		}
	}()

	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	consumerCtx, cancelConsumer := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelConsumer()
	done := make(chan error, 1)
	go func() { done <- a.consumer.Run(consumerCtx) }()
	logger.Info("kpi consumer starting", "topic", inboundkafka.KPITopic)

	consumerEnded, runErr := waitForEnd(sigCtx, logger, a.metrics, done, srvErr)
	a.readiness.SetNotReady()
	if runErr == nil && cfg.drainDelay > 0 {
		logger.Info("shutdown: readiness flipped to not-ready; waiting for traffic to drain", "drain_delay", cfg.drainDelay.String())
		time.Sleep(cfg.drainDelay)
	}
	// The message in flight is applied or left uncommitted; the pool closes after the consumer has stopped.
	cancelConsumer()
	if !consumerEnded {
		if cerr := <-done; cerr != nil && !errors.Is(cerr, context.Canceled) {
			logger.Warn("kpi consumer ended with an error on shutdown", "error", boundLine(errdesc.Describe(cerr)))
		}
	}
	_ = a.consumer.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return errors.Join(runErr, srv.Shutdown(shutdownCtx))
}

// waitForEnd blocks until the process is asked to stop (nil), the admin server fails, or the consumer ends on its own: that is an
// error, counted and logged, and the process exits so the pod restarts. The bool says whether the consumer's own end was the reason.
func waitForEnd(sig context.Context, logger *slog.Logger, metrics *telemetry.KPIMetrics, done <-chan error, srvErr <-chan error) (consumerEnded bool, err error) {
	select {
	case <-sig.Done():
		return false, nil
	case serr := <-srvErr:
		return false, fmt.Errorf("admin server: %w", serr)
	case cerr := <-done:
		metrics.ConsumerStopped()
		runErr := errConsumerStopped
		if cerr != nil {
			runErr = fmt.Errorf("%w: %w", errConsumerStopped, cerr)
		}
		logger.Error("kpi consumer stopped; exiting so the pod restarts", "error", boundLine(errdesc.Describe(runErr)))
		return true, runErr
	}
}

// newAdminServer serves the probes and the metrics of the projector on the admin port: it serves no report.
func newAdminServer(readiness *inboundhttp.Readiness, metrics *telemetry.KPIMetrics) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !readiness.Ready() || len(readiness.Failing(r.Context())) > 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"not_ready"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"ready"}`))
	})
	mux.Handle("GET /metrics", metrics.Handler())
	return &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
}

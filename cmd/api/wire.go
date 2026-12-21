package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
	"github.com/claudioed/workforce-scheduling/internal/application/housekeeping"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// Limits of the HTTP server. The header and body reads are bounded in time, an idle keep-alive
// connection is closed, and the header block has a size limit; the body has its own (64 KiB, in the
// adapter).
const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 30 * time.Second
	idleTimeout       = 120 * time.Second
	maxHeaderBytes    = 64 << 10
)

// newHTTPServer is the server every request goes through, with the limits above.
func newHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler: handler, ReadHeaderTimeout: readHeaderTimeout, ReadTimeout: readTimeout, IdleTimeout: idleTimeout, MaxHeaderBytes: maxHeaderBytes,
	}
}

// startPurger runs the idempotency purge in the background and returns the func that stops it: it
// cancels the loop and waits for a pass in flight, so the pool can be closed right after. The loop
// outlives the context that starts shutdown, which only the returned func ends.
func startPurger(ctx context.Context, p *housekeeping.IdempotencyPurger, interval time.Duration) (stop func()) {
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(loopCtx, interval)
	}()
	return func() {
		cancel()
		<-done
	}
}

// stopBackgroundThenClosePool is the tail of the shutdown order: the loops that use the pool stop
// (and finish what they were doing) before the pool closes.
func stopBackgroundThenClosePool(stopPurger, closePool func()) {
	stopPurger()
	closePool()
}

// app is everything run needs to serve and to close.
type app struct {
	pool      *pgxpool.Pool
	server    *http.Server
	readiness *inboundhttp.Readiness
	purger    *housekeeping.IdempotencyPurger
}

// wire runs the migrations, opens the pool and builds the router over the real adapters.
func wire(ctx context.Context, cfg config, logger *slog.Logger) (*app, error) {
	if err := postgres.RunMigrations(postgres.MigrationsURL(cfg.databaseURL, cfg.migrationsURL)); err != nil {
		return nil, fmt.Errorf("migrations: %w", err)
	}
	pool, err := postgres.NewPool(ctx, cfg.databaseURL)
	if err != nil {
		return nil, err
	}
	metrics, err := telemetry.NewMetrics()
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("metrics: %w", err)
	}
	uow := postgres.NewUnitOfWork(pool)
	svc := usecases.NewService(usecases.Deps{
		Patterns: postgres.NewPatternRepo(pool), Shifts: postgres.NewShiftRepo(pool), UoW: uow,
		Clock: system.Clock{}, Ids: system.NewIdGenerator(),
		// The events a command raises are encoded as CloudEvents and inserted into the outbox in the
		// same transaction as the write; the relay publishes them afterwards.
		Events: postgres.NewOutboxWriter(pool, events.Encoder{}),
	})
	idempotency := postgres.NewIdempotencyStore(pool)
	readiness := inboundhttp.NewReadiness(0, 0, inboundhttp.Dependency{Name: "postgres", Check: pool.Ping})
	handler := inboundhttp.NewRouter(&inboundhttp.Server{
		Service: svc, Idempotency: idempotency, UoW: uow, Readiness: readiness,
		Metrics: metrics.Handler(), Observe: metrics.ObserveHTTP, Logger: logger, ServiceName: cfg.serviceName,
	})
	return &app{
		pool: pool, readiness: readiness, server: newHTTPServer(handler),
		purger: housekeeping.NewIdempotencyPurger(idempotency, system.Clock{}, metrics),
	}, nil
}

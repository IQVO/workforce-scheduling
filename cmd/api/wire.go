package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/discard"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// app is everything run needs to serve and to close.
type app struct {
	pool      *pgxpool.Pool
	server    *http.Server
	readiness *inboundhttp.Readiness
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
		// Temporary: the transactional outbox replaces the discard sink in the next change; until then
		// the domain events a command raises are not published (nothing consumes them yet).
		Events: discard.EventSink{},
	})
	readiness := inboundhttp.NewReadiness(0, 0, inboundhttp.Dependency{Name: "postgres", Check: pool.Ping})
	handler := inboundhttp.NewRouter(&inboundhttp.Server{
		Service: svc, Idempotency: postgres.NewIdempotencyStore(pool), UoW: uow, Readiness: readiness,
		Metrics: metrics.Handler(), Observe: metrics.ObserveHTTP, Logger: logger, ServiceName: cfg.serviceName,
	})
	return &app{
		pool: pool, readiness: readiness,
		server: &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second},
	}, nil
}

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	outboundkafka "github.com/claudioed/workforce-scheduling/internal/adapters/outbound/kafka"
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

// startLoop runs run in the background and returns the func that stops it: it cancels the loop and
// waits for the pass in flight, so the pool can be closed right after. The loop outlives the context
// that starts shutdown, which only the returned func ends.
func startLoop(ctx context.Context, run func(ctx context.Context)) (stop func()) {
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(loopCtx)
	}()
	return func() {
		cancel()
		<-done
	}
}

// startPurger runs the idempotency purge in the background; stop ends it after the pass in flight.
func startPurger(ctx context.Context, p *housekeeping.IdempotencyPurger, interval time.Duration) (stop func()) {
	return startLoop(ctx, func(ctx context.Context) { p.Run(ctx, interval) })
}

// startOutboxPurger runs the purge of published outbox rows in the background.
func startOutboxPurger(ctx context.Context, p *housekeeping.OutboxPurger, interval time.Duration) (stop func()) {
	return startLoop(ctx, func(ctx context.Context) { p.Run(ctx, interval) })
}

// startRelay runs the outbox relay in the background. Stopping it ends the claiming of new rows
// and waits for the send in flight: its row is marked published before stop returns.
func startRelay(ctx context.Context, r *postgres.OutboxRelay) (stop func()) {
	return startLoop(ctx, func(ctx context.Context) { _ = r.Run(ctx) })
}

// stopBackgroundThenClosePool is the tail of the shutdown order: the loops that use the pool stop
// (and finish what they were doing), in the order given, before the pool closes.
func stopBackgroundThenClosePool(stops []func(), closePool func()) {
	for _, stop := range stops {
		stop()
	}
	closePool()
}

// app is everything run needs to serve and to close.
type app struct {
	pool          *pgxpool.Pool
	server        *http.Server
	readiness     *inboundhttp.Readiness
	purger        *housekeeping.IdempotencyPurger
	outboxPurger  *housekeeping.OutboxPurger
	relay         *postgres.OutboxRelay
	closeProducer func() error
}

// shutdownOrder is the order the background parts stop in: the relay first (it stops claiming and
// finishes its send), then the Kafka writer it used, then the purges. The caller closes the pool after
// all of them.
func shutdownOrder(stopRelay, closeProducer, stopPurger, stopOutboxPurger func()) []func() {
	return []func(){stopRelay, closeProducer, stopPurger, stopOutboxPurger}
}

// backgroundStops starts the relay and both purges and returns their stops in shutdown order.
func (a *app) backgroundStops(ctx context.Context, cfg config) []func() {
	return shutdownOrder(
		startRelay(ctx, a.relay),
		func() { _ = a.closeProducer() },
		startPurger(ctx, a.purger, cfg.purgeInterval),
		startOutboxPurger(ctx, a.outboxPurger, cfg.purgeInterval),
	)
}

// newOutboxRelay builds the relay from the configuration: every outbox variable that shapes it is
// applied here and nowhere else (the cap inline, as the fleet sensor requires of every composition
// root).
func newOutboxRelay(pool *pgxpool.Pool, sink postgres.Sink, logger *slog.Logger, cfg config, obs postgres.RelayObserver) *postgres.OutboxRelay {
	return postgres.NewOutboxRelay(pool, sink, logger,
		postgres.WithInterval(cfg.relayInterval), postgres.WithBatchSize(cfg.relayBatch),
		postgres.WithMaxAttempts(cfg.maxAttempts), postgres.WithObserver(obs))
}

// wire runs the migrations, opens the pool and builds the router, the relay and the purges over the
// real adapters.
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
	outbox := postgres.NewOutboxStore(pool)
	if err := metrics.WatchOutbox(func(ctx context.Context) (telemetry.Backlog, error) {
		b, err := outbox.Backlog(ctx, cfg.maxAttempts)
		return telemetry.Backlog{Pending: b.Pending, Parked: b.Parked, OldestAge: b.OldestAge}, err
	}); err != nil {
		pool.Close()
		return nil, fmt.Errorf("metrics: %w", err)
	}
	uow := postgres.NewUnitOfWork(pool)
	svc := usecases.NewService(usecases.Deps{
		Patterns: postgres.NewPatternRepo(pool), Shifts: postgres.NewShiftRepo(pool), Rules: postgres.NewRulePolicyRepo(pool), UoW: uow,
		Clock: system.Clock{}, Ids: system.NewIdGenerator(),
		// The events a command raises are encoded as CloudEvents and inserted into the outbox in the
		// same transaction as the write; the relay publishes them afterwards.
		Events: postgres.NewOutboxWriter(pool, events.Encoder{}),
	})
	profiles := usecases.NewProfileService(usecases.ProfileDeps{
		Profiles: postgres.NewProfileRepo(pool), UoW: uow, Clock: system.Clock{}, Events: postgres.NewOutboxWriter(pool, events.Encoder{}),
	})
	ruleSvc := usecases.NewRulesService(usecases.RulesDeps{
		Rules: postgres.NewRulePolicyRepo(pool), UoW: uow, Clock: system.Clock{}, Events: postgres.NewOutboxWriter(pool, events.Encoder{}),
	})
	schedules := usecases.NewScheduleService(usecases.ScheduleDeps{
		Schedules: postgres.NewScheduleRepo(pool), Roster: postgres.NewRosterRepo(pool), Profiles: postgres.NewProfileRepo(pool), Rules: postgres.NewRulePolicyRepo(pool),
		// Time off is not a concept of this service yet: nobody is ever blocked. A later adapter replaces this one.
		Availability: availability.NoTimeOff{}, UoW: uow, Clock: system.Clock{}, Events: postgres.NewOutboxWriter(pool, events.Encoder{}),
		Coverage: postgres.NewCoverageProjector(pool),
	})
	idempotency := postgres.NewIdempotencyStore(pool)
	// Readiness is Postgres only: the outbox absorbs a broker outage, so a Kafka that is down must not
	// take the API out of service. The pending and oldest-age gauges are the signal for the relay.
	readiness := inboundhttp.NewReadiness(0, 0, inboundhttp.Dependency{Name: "postgres", Check: pool.Ping})
	handler := inboundhttp.NewRouter(&inboundhttp.Server{
		Service: svc, Profiles: profiles, Rules: ruleSvc, Schedules: schedules, Idempotency: idempotency, UoW: uow, Readiness: readiness,
		Metrics: metrics.Handler(), Observe: metrics.ObserveHTTP, Logger: logger, ServiceName: cfg.serviceName,
	})
	sink := outboundkafka.NewSink(cfg.kafkaBrokers)
	return &app{
		pool: pool, readiness: readiness, server: newHTTPServer(handler),
		purger:        housekeeping.NewIdempotencyPurger(idempotency, system.Clock{}, metrics),
		outboxPurger:  housekeeping.NewOutboxPurger(outbox, system.Clock{}, cfg.retention, metrics),
		relay:         newOutboxRelay(pool, sink, logger, cfg, metrics),
		closeProducer: sink.Close,
	}, nil
}

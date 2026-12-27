package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	inboundkafka "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/kafka"
	outboundkafka "github.com/claudioed/workforce-scheduling/internal/adapters/outbound/kafka"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/postgres"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/system"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
	"github.com/claudioed/workforce-scheduling/internal/application/errdesc"
	"github.com/claudioed/workforce-scheduling/internal/application/housekeeping"
	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/composition"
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

// newLabourPlanConsumer builds the consumer of warehouse-planning's LabourPlanCommitted, or none: it is off unless
// LABOUR_PLAN_CONSUMER_GROUP is set, so a process that is not meant to read the topic never joins a group.
func newLabourPlanConsumer(cfg config, apply *usecases.RecordLabourRequirement, obs ports.ConsumerObserver, logger *slog.Logger) *inboundkafka.LabourPlanConsumer {
	if cfg.labourPlanGroup == "" {
		return nil
	}
	return inboundkafka.NewLabourPlanConsumer(cfg.kafkaBrokers, inboundkafka.LabourPlanTopic, cfg.labourPlanGroup, apply, obs, logger)
}

// newAttendanceConsumer builds the consumer of workforce-management's attendance facts, or none: it is off unless
// ATTENDANCE_CONSUMER_GROUP is set, so a process that is not meant to read the topic never joins a group.
func newAttendanceConsumer(cfg config, apply *usecases.RecordAttendance, obs ports.ConsumerObserver, logger *slog.Logger) *inboundkafka.AttendanceConsumer {
	if cfg.attendanceGroup == "" {
		return nil
	}
	return inboundkafka.NewAttendanceConsumer(cfg.kafkaBrokers, inboundkafka.AttendanceTopic, cfg.attendanceGroup, apply, obs, logger)
}

// startSweeper runs the sweeper of the adherence in the background; stop ends it after the pass in flight. It writes to the
// outbox, so it stops before the relay does, with the consumers.
func startSweeper(ctx context.Context, s *housekeeping.AdherenceSweeper, interval time.Duration) (stop func()) {
	return startLoop(ctx, func(ctx context.Context) { s.Run(ctx, interval) })
}

// newSweeper builds the sweeper of the adherence, or none: it is built only when the attendance consumer is (the group is
// set), because a sweeper with no consumer would judge every published assignment a no show, and when
// ATTENDANCE_SWEEP_INTERVAL is not 0.
// sweepBudget is how long a pass may keep draining after its first batch: half the interval, so a pass is over before the
// next one is due.
func sweepBudget(cfg config) time.Duration { return cfg.sweepInterval / 2 }

func newSweeper(cfg config, pass housekeeping.Passer, metrics *telemetry.Metrics, logger *slog.Logger) *housekeeping.AdherenceSweeper {
	if cfg.attendanceGroup == "" || cfg.sweepInterval <= 0 {
		return nil
	}
	return &housekeeping.AdherenceSweeper{Sweep: pass, Observer: metrics.Attendance(), Logger: logger, Bound: func(err error) string { return inboundkafka.BoundCause(errors.New(errdesc.Describe(err))) }}
}

// runnable is a consumer the composition root can run and close.
type runnable interface {
	Run(ctx context.Context) error
	Close() error
}

// consumerSupervision is what a consumer that ends on its own needs: the logger of the process, the counter of that
// end and the way out. The exit is a field so a test can watch it; the composition root passes os.Exit.
type consumerSupervision struct {
	// name says which consumer ended, in the line that is logged (a constant, never a value read from a message).
	name    string
	logger  *slog.Logger
	stopped func()
	exit    func(int)
}

// superviseConsumer is the supervision of the real process: the process logger, the metric and os.Exit.
func superviseConsumer(logger *slog.Logger, metrics *telemetry.Metrics) consumerSupervision {
	return consumerSupervision{name: "labour plan", logger: logger, stopped: metrics.ConsumerStopped, exit: os.Exit}
}

// superviseAttendance is the supervision of the attendance consumer: the same logger and exit, a counter of its own.
func superviseAttendance(logger *slog.Logger, metrics *telemetry.Metrics) consumerSupervision {
	return consumerSupervision{name: "attendance", logger: logger, stopped: metrics.Attendance().ConsumerStopped, exit: os.Exit}
}

// startConsumer runs the labour plan consumer in the background. Stopping it cancels the loop, waits for the message
// in flight and closes the reader and the dead-letter writer: a message cut short is left uncommitted and read again on
// the next start. Run returns an error only when a commit or a dead-letter write fails (the offset was not committed
// either). Left alone that would end the goroutine, keep the pod Running and Ready and stop the copy for good, so an
// end on the consumer's own account is logged through the injected logger (the text bounded, line breaks stripped here),
// counted, and followed by exit(1): the pod restarts and the consumer resumes from its committed offset. An end that
// follows the stop of the process, and a nil return, are not failures.
func startConsumer(ctx context.Context, c runnable, sup consumerSupervision) (stop func()) {
	stopLoop := startLoop(ctx, func(ctx context.Context) {
		err := c.Run(ctx)
		if err == nil || ctx.Err() != nil {
			return
		}
		reason := strings.ReplaceAll(strings.ReplaceAll(inboundkafka.BoundCause(errors.New(errdesc.Describe(err))), "\r", ""), "\n", "")
		sup.logger.Error(sup.name+" consumer stopped; exiting so the pod restarts", "error", reason)
		sup.stopped()
		sup.exit(1)
	})
	return func() {
		stopLoop()
		_ = c.Close()
	}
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
	// labourPlan is nil unless LABOUR_PLAN_CONSUMER_GROUP is set.
	labourPlan  *inboundkafka.LabourPlanConsumer
	supervision consumerSupervision
	// attendance is nil unless ATTENDANCE_CONSUMER_GROUP is set; sweeper is nil when ATTENDANCE_SWEEP_INTERVAL is 0.
	attendance            *inboundkafka.AttendanceConsumer
	attendanceSupervision consumerSupervision
	sweeper               *housekeeping.AdherenceSweeper
}

// shutdownOrder is the order the background parts stop in: the consumer first (it writes to the outbox, so
// it stops before the relay that drains the outbox), then the relay (it stops claiming and finishes its send), then the Kafka writer it used, then the purges. The caller closes the pool after
// all of them.
func shutdownOrder(stopConsumer, stopRelay, closeProducer, stopPurger, stopOutboxPurger func()) []func() {
	return []func(){stopConsumer, stopRelay, closeProducer, stopPurger, stopOutboxPurger}
}

// backgroundStops starts the relay and both purges and returns their stops in shutdown order.
func (a *app) backgroundStops(ctx context.Context, cfg config) []func() {
	// everything that writes to the outbox stops before the relay: the two consumers and the sweeper, in the order they started
	var writers []func()
	if a.labourPlan != nil { // off unless LABOUR_PLAN_CONSUMER_GROUP is set
		writers = append(writers, startConsumer(ctx, a.labourPlan, a.supervision))
	}
	if a.attendance != nil { // off unless ATTENDANCE_CONSUMER_GROUP is set
		writers = append(writers, startConsumer(ctx, a.attendance, a.attendanceSupervision))
	}
	if a.sweeper != nil { // off when ATTENDANCE_SWEEP_INTERVAL is 0
		writers = append(writers, startSweeper(ctx, a.sweeper, cfg.sweepInterval))
	}
	stopWriters := func() {
		for _, stop := range writers {
			stop()
		}
	}
	return shutdownOrder(
		stopWriters,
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
// real adapters. The use cases are the ones cmd/mcp wires too (internal/composition).
func wire(ctx context.Context, cfg config, logger *slog.Logger, clock ports.Clock) (*app, error) {
	pool, err := composition.OpenPool(ctx, cfg.databaseURL, cfg.migrationsURL)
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
	uc := composition.NewUseCases(pool, cfg.adherence, clock)
	// Readiness is Postgres only: the outbox absorbs a broker outage, so a Kafka that is down must not
	// take the API out of service. The pending and oldest-age gauges are the signal for the relay.
	readiness := inboundhttp.NewReadiness(0, 0, inboundhttp.Dependency{Name: "postgres", Check: pool.Ping})
	handler := inboundhttp.NewRouter(&inboundhttp.Server{
		Service: uc.Calendar, Profiles: uc.Profiles, Rules: uc.Rules, Schedules: uc.Schedules, TimeOff: uc.TimeOff, Flex: uc.Flex, Coverage: uc.Coverage, Adherence: uc.Adherence, Proposals: uc.Proposals, Idempotency: uc.Idempotency, UoW: uc.UoW, Readiness: readiness,
		Metrics: metrics.Handler(), Observe: metrics.ObserveHTTP, Logger: logger, ServiceName: cfg.serviceName,
	})
	uc.SweepAdherence.Budget = sweepBudget(cfg)
	sink := outboundkafka.NewSink(cfg.kafkaBrokers)
	return &app{
		labourPlan:  newLabourPlanConsumer(cfg, uc.RecordLabour, metrics, logger),
		supervision: superviseConsumer(logger, metrics),
		attendance:  newAttendanceConsumer(cfg, uc.RecordAttendance, metrics.Attendance(), logger), attendanceSupervision: superviseAttendance(logger, metrics),
		sweeper: newSweeper(cfg, uc.SweepAdherence, metrics, logger),
		pool:    pool, readiness: readiness, server: newHTTPServer(handler),
		purger:        housekeeping.NewIdempotencyPurger(uc.Idempotency, system.Clock{}, metrics),
		outboxPurger:  housekeeping.NewOutboxPurger(outbox, system.Clock{}, cfg.retention, metrics),
		relay:         newOutboxRelay(pool, sink, logger, cfg, metrics),
		closeProducer: sink.Close,
	}, nil
}

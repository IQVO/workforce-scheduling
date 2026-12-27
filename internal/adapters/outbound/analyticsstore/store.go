// Package analyticsstore is the Postgres adapter of the KPI projection: the writer the analytics projector holds and the
// reader the reports process holds, over the ANALYTICAL database (ADR 0021), a database of its own with a migration set of
// its own. It names no associate: an assignment is a row of a one-way reference.
package analyticsstore

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/exaring/otelpgx"
	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	_ "github.com/golang-migrate/migrate/v4/database/postgres" // the postgres:// driver
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/migrations/analytics"
)

// Pool limits. The writer is one consumer applying small transactions; the reader serves stateless GETs.
const (
	// WriterMaxConns is the connection ceiling of the projector.
	WriterMaxConns = 5
	// ReaderMaxConns is the connection ceiling of one reports process.
	ReaderMaxConns = 5
	// WriterStatementTimeout bounds one statement of the projector.
	WriterStatementTimeout = "10s"
	// ReaderStatementTimeout bounds one report query: a window is at most a year of one site, and nothing may hold a
	// connection beyond it.
	ReaderStatementTimeout = "15s"
	// migrationsTable keeps the migration state apart from any table of the same name in the OLTP database.
	migrationsTable = "kpi_schema_migrations"
)

// MigrationsURL is databaseURL with the table that records the migrations named, so the analytical set can never collide with
// the OLTP set should the two ever share a server.
func MigrationsURL(databaseURL string) (string, error) {
	u, err := url.Parse(databaseURL)
	if err != nil {
		return "", errors.New("the analytical database url is not a url")
	}
	q := u.Query()
	q.Set("x-migrations-table", migrationsTable)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Migrator opens a golang-migrate runner over the embedded analytical migrations. The caller closes it.
func Migrator(databaseURL string) (*migrate.Migrate, error) {
	target, err := MigrationsURL(databaseURL)
	if err != nil {
		return nil, err
	}
	src, err := iofs.New(analytics.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("open embedded analytical migrations: %w", err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", src, target)
	if err != nil {
		return nil, fmt.Errorf("open the analytical database: %w", redactedMigrate(err))
	}
	return m, nil
}

// Migrate applies every pending migration of the analytical set against databaseURL. Running it again is a no-op. Only the
// projector calls it: the reader never changes the schema.
func Migrate(databaseURL string) error {
	m, err := Migrator(databaseURL)
	if err != nil {
		return err
	}
	defer func() { _, _ = m.Close() }()
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("apply analytical migrations: %w", redactedMigrate(err))
	}
	return nil
}

// redactedMigrate exposes the driver error of a failed migration without the text golang-migrate quotes from the database.
func redactedMigrate(err error) error {
	var dbErr database.Error
	if errors.As(err, &dbErr) && dbErr.OrigErr != nil {
		return fmt.Errorf("migration failed at line %d: %w", dbErr.Line, dbErr.OrigErr)
	}
	return err
}

// NewPool opens the pool of the WRITER over databaseURL.
func NewPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	return newPool(ctx, databaseURL, WriterMaxConns, WriterStatementTimeout, false)
}

// NewReadOnlyPool opens the pool of the READER: every connection is pinned to a read-only transaction default
// (default_transaction_read_only=on), so a bug in the reports cannot change the projection even if the role could.
func NewReadOnlyPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	return newPool(ctx, databaseURL, ReaderMaxConns, ReaderStatementTimeout, true)
}

func newPool(ctx context.Context, databaseURL string, maxConns int32, timeout string, readOnly bool) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, errors.New("parse the analytical database url")
	}
	cfg.MaxConns = maxConns
	cfg.ConnConfig.Tracer = redactingTracer{otelpgx.NewTracer()}
	if readOnly {
		if cfg.ConnConfig.RuntimeParams == nil {
			cfg.ConnConfig.RuntimeParams = map[string]string{}
		}
		cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	}
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET statement_timeout = '"+timeout+"'")
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open the analytical pool: %w", err)
	}
	if err := otelpgx.RecordStats(pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("pool stats: %w", err)
	}
	return pool, nil
}

// redactingTracer is otelpgx's tracer with the error texts removed: a Postgres message quotes the values of the row it
// refused. The SQLSTATE stays.
type redactingTracer struct{ *otelpgx.Tracer }

func redact(err error) error {
	var pgErr *pgconn.PgError
	switch {
	case err == nil, errors.Is(err, pgx.ErrNoRows), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.As(err, &pgErr):
		return &pgconn.PgError{Severity: pgErr.Severity, Code: pgErr.Code, Message: "redacted"}
	}
	return errors.New("database call failed")
}

func (t redactingTracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	data.Err = redact(data.Err)
	t.Tracer.TraceQueryEnd(ctx, conn, data)
}

func (t redactingTracer) TraceBatchQuery(ctx context.Context, conn *pgx.Conn, data pgx.TraceBatchQueryData) {
	data.Err = redact(data.Err)
	t.Tracer.TraceBatchQuery(ctx, conn, data)
}

func (t redactingTracer) TraceBatchEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceBatchEndData) {
	data.Err = redact(data.Err)
	t.Tracer.TraceBatchEnd(ctx, conn, data)
}

func (t redactingTracer) TraceConnectEnd(ctx context.Context, data pgx.TraceConnectEndData) {
	data.Err = redact(data.Err)
	t.Tracer.TraceConnectEnd(ctx, data)
}

func (t redactingTracer) TracePrepareEnd(ctx context.Context, conn *pgx.Conn, data pgx.TracePrepareEndData) {
	data.Err = redact(data.Err)
	t.Tracer.TracePrepareEnd(ctx, conn, data)
}

// classify marks a write the database refused because of the data itself (SQLSTATE class 22 or 23) as one no retry can fix.
func classify(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && len(pgErr.Code) >= 2 && (pgErr.Code[:2] == "22" || pgErr.Code[:2] == "23") {
		return fmt.Errorf("%w: %w", ports.ErrStoreRejected, err)
	}
	return err
}

package postgres

import (
	"errors"
	"fmt"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	_ "github.com/golang-migrate/migrate/v4/database/postgres" // the postgres:// driver
	"github.com/golang-migrate/migrate/v4/source/iofs"

	"github.com/claudioed/workforce-scheduling/migrations"
)

// MigrationsURL picks the database URL the migrations run against: migrationsDatabaseURL when
// it is not empty, else databaseURL. DDL needs a direct (session) connection, so a deployment
// behind a transaction pooler passes the direct URL as the second argument.
func MigrationsURL(databaseURL, migrationsDatabaseURL string) string {
	if migrationsDatabaseURL != "" {
		return migrationsDatabaseURL
	}
	return databaseURL
}

// Migrator opens a golang-migrate runner over the embedded migrations. The caller closes it.
func Migrator(databaseURL string) (*migrate.Migrate, error) {
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("open embedded migrations: %w", err)
	}
	return migrate.NewWithSourceInstance("iofs", src, databaseURL)
}

// RunMigrations applies every pending embedded migration against databaseURL. Running it again
// is a no-op.
func RunMigrations(databaseURL string) error {
	m, err := Migrator(databaseURL)
	if err != nil {
		return err
	}
	defer func() { _, _ = m.Close() }()
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("apply migrations: %w", unwrappable(err))
	}
	return nil
}

// unwrappable exposes the driver error inside golang-migrate's database.Error, whose text quotes it but which has no
// Unwrap: without this, redaction of a failed migration cannot tell that it is a Postgres error.
func unwrappable(err error) error {
	var dbErr database.Error
	if errors.As(err, &dbErr) && dbErr.OrigErr != nil {
		return fmt.Errorf("migration failed at line %d: %w", dbErr.Line, dbErr.OrigErr)
	}
	return err
}

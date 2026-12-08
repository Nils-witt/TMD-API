// Package postgres implements persistence ports on PostgreSQL using pgx.
package postgres

import (
	"context"
	"embed"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"nilswitt.dev/tmd-kit/tokens"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Open connects to the database at url and verifies the connection.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("postgres: parsing config: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: connecting: %w", err)
	}

	return pool, nil
}

// Migrate applies all pending embedded migrations, then tmd-kit's token
// migrations, which need the API's to have dropped its older token tables.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	err := withProvider(pool, func(p *goose.Provider) error {
		if _, err := p.Up(ctx); err != nil {
			return fmt.Errorf("postgres: applying migrations: %w", err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	if err := tokens.Migrate(ctx, pool); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}

	return nil
}

// withProvider runs fn with a goose provider for the embedded migrations.
// The provider holds a PostgreSQL advisory lock while it migrates, so
// instances starting together apply the migrations one after the other.
func withProvider(pool *pgxpool.Pool, fn func(*goose.Provider) error) error {
	db := stdlib.OpenDBFromPool(pool)
	defer func() { _ = db.Close() }()

	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("creating migration locker: %w", err)
	}

	provider, err := goose.NewProvider(goose.DialectPostgres, db, mustSub(migrations, "migrations"),
		goose.WithSessionLocker(locker))
	if err != nil {
		return fmt.Errorf("creating migration provider: %w", err)
	}

	return fn(provider)
}

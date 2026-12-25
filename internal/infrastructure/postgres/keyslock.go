package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// WithKeysLock runs fn while no other instance on the database does.
func WithKeysLock(ctx context.Context, pool *pgxpool.Pool, fn func() error) error {
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('tmd-api keys', 0))`); err != nil {
			return fmt.Errorf("waiting for the lock: %w", err)
		}

		return fn()
	})
	if err != nil {
		return fmt.Errorf("server keys: %w", err)
	}

	return nil
}

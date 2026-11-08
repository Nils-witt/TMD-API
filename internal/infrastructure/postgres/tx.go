package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// writeTx runs fn in a transaction attributed to the actor in ctx. The actor
// is handed to the database triggers that maintain created_by / updated_by
// and the audit log (see migration 00003). Without an actor it fails with
// domain.ErrNoActor before touching the database.
func writeTx(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	actor, ok := domain.ActorFrom(ctx)
	if !ok {
		return domain.ErrNoActor
	}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.actor', $1, true)`, actor); err != nil {
			return fmt.Errorf("setting actor: %w", err)
		}
		return fn(tx)
	})
	if err != nil {
		return fmt.Errorf("write transaction: %w", err)
	}
	return nil
}

// notFound reports whether err means that no row matched: no rows at all,
// or a key that is not a valid UUID (invalid_text_representation).
func notFound(err error) bool {
	if errors.Is(err, pgx.ErrNoRows) {
		return true
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "22P02"
}

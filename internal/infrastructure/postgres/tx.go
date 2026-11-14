package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// errPreconditionCode is the SQLSTATE entity_meta raises when the
// transaction's precondition (app.if_match) fails (see migration 00022).
const errPreconditionCode = "UG412"

// writeTx runs fn in a transaction attributed to the actor in ctx. The actor
// is handed to the database triggers that maintain created_by / updated_by
// and the audit log (see migration 00003). Without an actor it fails with
// domain.ErrNoActor before touching the database.
//
// A domain.Precondition in ctx is handed to the triggers too (migration
// 00022): updating its entity fails with domain.ErrPreconditionFailed unless
// the entity is still at one of the expected versions.
func writeTx(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	actor, ok := domain.ActorFrom(ctx)
	if !ok {
		return domain.ErrNoActor
	}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.actor', $1, true)`, actor); err != nil {
			return fmt.Errorf("setting actor: %w", err)
		}
		if p, ok := domain.PreconditionFrom(ctx); ok {
			if _, err := tx.Exec(ctx, `SELECT set_config('app.if_match', $1, true)`, ifMatchSetting(p)); err != nil {
				return fmt.Errorf("setting precondition: %w", err)
			}
		}
		return fn(tx)
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == errPreconditionCode {
		return fmt.Errorf("%w: %s", domain.ErrPreconditionFailed, pgErr.Message)
	}
	if err != nil {
		return fmt.Errorf("write transaction: %w", err)
	}
	return nil
}

// ifMatchSetting renders p as app.if_match: "<id> <ts>[,<ts>...]".
func ifMatchSetting(p domain.Precondition) string {
	versions := make([]string, len(p.UpdatedAt))
	for i, t := range p.UpdatedAt {
		versions[i] = t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
	}
	return p.EntityID + " " + strings.Join(versions, ",")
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

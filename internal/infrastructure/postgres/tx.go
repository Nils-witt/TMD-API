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
	"github.com/nils-witt/universal-go-api/internal/usecase"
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
//
// Before it commits, the transaction writes the worker inbox rows of the
// changes fn made that start workflows (see writeInboxEvents); once
// committed, they are handed to the pool's InboxPublisher.
func writeTx(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	actor, ok := domain.ActorFrom(ctx)
	if !ok {
		return domain.ErrNoActor
	}

	var inboxIDs []string

	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.actor', $1, true)`, actor); err != nil {
			return fmt.Errorf("setting actor: %w", err)
		}

		a := attributionOf(ctx, actor)
		if _, err := tx.Exec(ctx, `
SELECT set_config('app.function_id', $1, true), set_config('app.function', $2, true),
       set_config('app.scope_id', $3, true), set_config('app.scope', $4, true)`,
			a.functionID, a.function, a.scopeID, a.scope); err != nil {
			return fmt.Errorf("setting attribution: %w", err)
		}

		if p, ok := domain.PreconditionFrom(ctx); ok {
			if _, err := tx.Exec(ctx, `SELECT set_config('app.if_match', $1, true)`, ifMatchSetting(p)); err != nil {
				return fmt.Errorf("setting precondition: %w", err)
			}
		}

		if err := fn(tx); err != nil {
			return err
		}

		var err error

		inboxIDs, err = writeInboxEvents(ctx, tx, actor)

		return err
	})

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == errPreconditionCode {
		return fmt.Errorf("%w: %s", domain.ErrPreconditionFailed, pgErr.Message)
	}

	if err != nil {
		return fmt.Errorf("write transaction: %w", err)
	}

	publishInbox(ctx, pool, inboxIDs)

	return nil
}

// attribution is the user function and scope a change is recorded with
// (migration 00027).
type attribution struct {
	functionID, function, scopeID, scope string
}

// attributionOf returns the attribution of a change by actor in ctx: the
// session's function and scope, "system" for the application itself (the
// LDAP sync, workflows), and nothing for a caller without a session.
func attributionOf(ctx context.Context, actor string) attribution {
	if s, ok := domain.SessionFrom(ctx); ok {
		scope := s.ScopeName
		if s.ScopeID == "" {
			scope = domain.GlobalScopeName
		}

		return attribution{functionID: s.FunctionID, function: s.FunctionName, scopeID: s.ScopeID, scope: scope}
	}

	if actor == domain.SystemActor || strings.HasPrefix(actor, usecase.WorkflowActorPrefix) {
		return attribution{
			functionID: domain.SystemActor, function: domain.SystemActor,
			scopeID: domain.SystemActor, scope: domain.SystemActor,
		}
	}

	return attribution{}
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

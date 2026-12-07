package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// MCPTokenRepository implements usecase.MCPTokenRepository.
type MCPTokenRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.MCPTokenRepository = (*MCPTokenRepository)(nil)

// NewMCPTokenRepository creates an MCPTokenRepository.
func NewMCPTokenRepository(pool *pgxpool.Pool) *MCPTokenRepository {
	return &MCPTokenRepository{pool: pool}
}

var selectMCPTokens = `SELECT t.id::text, t.user_id::text, u.username, t.name, t.scopes, coalesce(t.function::text, ''), coalesce(t.scope::text, ''), t.expires_at, s.last_used_at, ` +
	metaColumns("t") + ` FROM mcp_tokens t
JOIN users u ON u.id = t.user_id
JOIN mcp_token_secrets s ON s.token_id = t.id
WHERE t.deleted_at IS NULL`

func scanMCPToken(row pgx.Row) (domain.MCPToken, error) {
	var t domain.MCPToken
	if err := row.Scan(append([]any{&t.ID, &t.UserID, &t.Username, &t.Name, &t.Scopes, &t.FunctionID, &t.ScopeID, &t.ExpiresAt, &t.LastUsedAt},
		metaDest(&t.Meta)...)...); err != nil {
		return domain.MCPToken{}, fmt.Errorf("scanning MCP token: %w", err)
	}

	t.Scopes = slicesx.NonNil(t.Scopes)

	return t, nil
}

// Create stores t for the active user t.Username with the secret's hash.
// An unknown or deleted user is domain.ErrInvalidReference.
func (r *MCPTokenRepository) Create(ctx context.Context, t domain.MCPToken, hash []byte) (domain.MCPToken, error) {
	t.Scopes = slicesx.NonNil(t.Scopes)

	var out domain.MCPToken

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		var id string

		err := tx.QueryRow(ctx, `INSERT INTO mcp_tokens (user_id, name, scopes, expires_at, function, scope)
SELECT u.id, $2, $3, $4, $5::uuid, $6::uuid FROM users u WHERE u.username = $1 AND u.deleted_at IS NULL
RETURNING id::text`, t.Username, t.Name, t.Scopes, t.ExpiresAt, nullIfEmpty(t.FunctionID), nullIfEmpty(t.ScopeID)).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: unknown user %q", domain.ErrInvalidReference, t.Username)
		}

		if err != nil {
			return mapWriteErr(err)
		}

		if _, err := tx.Exec(ctx, `INSERT INTO mcp_token_secrets (token_id, token_hash) VALUES ($1::uuid, $2)`, id, hash); err != nil {
			return fmt.Errorf("storing MCP token hash: %w", mapWriteErr(err))
		}

		out, err = scanOne(tx.QueryRow(ctx, selectMCPTokens+` AND t.id = $1::uuid`, id), scanMCPToken, "MCP token", id)

		return err
	})

	return out, err
}

// Get returns the active token with the UUID id.
func (r *MCPTokenRepository) Get(ctx context.Context, id string) (domain.MCPToken, error) {
	return scanOne(r.pool.QueryRow(ctx, selectMCPTokens+` AND t.id = $1::uuid`, id), scanMCPToken, "MCP token", id)
}

// List returns the active tokens of username ("" for every user), newest
// first.
func (r *MCPTokenRepository) List(ctx context.Context, username string) ([]domain.MCPToken, error) {
	rows, err := r.pool.Query(ctx, selectMCPTokens+` AND ($1 = '' OR u.username = $1) ORDER BY t.id DESC`, username)
	return collect(rows, err, scanMCPToken, "MCP tokens")
}

// Revoke soft-deletes the active token with the UUID id. Its hash is kept,
// so a revoked secret can never match another token.
func (r *MCPTokenRepository) Revoke(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		return softDelete(ctx, tx, "mcp_tokens", id)
	})
}

// ByHash returns the active token whose secret has the SHA-256 hash.
func (r *MCPTokenRepository) ByHash(ctx context.Context, hash []byte) (domain.MCPToken, error) {
	return scanOne(r.pool.QueryRow(ctx, selectMCPTokens+` AND s.token_hash = $1`, hash), scanMCPToken, "MCP token", "by hash")
}

// TouchUsed sets the token's last use to now unless it was set less than
// every ago. It writes no audit entry and needs no actor.
func (r *MCPTokenRepository) TouchUsed(ctx context.Context, id string, now time.Time, every time.Duration) error {
	if _, err := r.pool.Exec(ctx, `UPDATE mcp_token_secrets SET last_used_at = $2
WHERE token_id = $1::uuid AND (last_used_at IS NULL OR last_used_at <= $3)`, id, now, now.Add(-every)); err != nil {
		return fmt.Errorf("recording MCP token use: %w", err)
	}

	return nil
}

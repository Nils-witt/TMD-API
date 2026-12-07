package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// LogoutRepository implements usecase.LogoutRepository.
type LogoutRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.LogoutRepository = (*LogoutRepository)(nil)

// NewLogoutRepository creates a LogoutRepository.
func NewLogoutRepository(pool *pgxpool.Pool) *LogoutRepository {
	return &LogoutRepository{pool: pool}
}

const selectLogouts = `SELECT id, issuer, subject, sid, issued_at, origin FROM provider_logouts`

func scanLogout(row pgx.Row) (domain.ProviderLogout, error) {
	var l domain.ProviderLogout
	if err := row.Scan(&l.ID, &l.Issuer, &l.Subject, &l.SID, &l.IssuedAt, &l.Origin); err != nil {
		return domain.ProviderLogout{}, fmt.Errorf("scanning provider logout: %w", err)
	}

	return l, nil
}

// Add stores l unless its ID is known and reports whether it was new.
func (r *LogoutRepository) Add(ctx context.Context, l domain.ProviderLogout, announce bool) (bool, error) {
	tag, err := r.pool.Exec(ctx, `
INSERT INTO provider_logouts (id, issuer, subject, sid, issued_at, origin, announced_at)
VALUES ($1, $2, $3, $4, $5, $6, CASE WHEN $7 THEN NULL ELSE now() END)
ON CONFLICT (id) DO NOTHING`, l.ID, l.Issuer, l.Subject, l.SID, l.IssuedAt, l.Origin, announce)
	if err != nil {
		return false, fmt.Errorf("storing provider logout: %w", err)
	}

	return tag.RowsAffected() == 1, nil
}

// Since returns the logouts issued after t.
func (r *LogoutRepository) Since(ctx context.Context, t time.Time) ([]domain.ProviderLogout, error) {
	rows, err := r.pool.Query(ctx, selectLogouts+` WHERE issued_at > $1`, t)
	return collect(rows, err, scanLogout, "provider logouts")
}

// Unannounced returns the logouts still to announce, oldest first.
func (r *LogoutRepository) Unannounced(ctx context.Context) ([]domain.ProviderLogout, error) {
	rows, err := r.pool.Query(ctx, selectLogouts+` WHERE announced_at IS NULL ORDER BY received_at`)
	return collect(rows, err, scanLogout, "unannounced provider logouts")
}

// MarkAnnounced records that the logout id was announced.
func (r *LogoutRepository) MarkAnnounced(ctx context.Context, id string) error {
	if _, err := r.pool.Exec(ctx, `UPDATE provider_logouts SET announced_at = now()
WHERE id = $1 AND announced_at IS NULL`, id); err != nil {
		return fmt.Errorf("marking provider logout announced: %w", err)
	}

	return nil
}

// DeleteBefore forgets the logouts issued before t.
func (r *LogoutRepository) DeleteBefore(ctx context.Context, t time.Time) error {
	if _, err := r.pool.Exec(ctx, `DELETE FROM provider_logouts WHERE issued_at < $1`, t); err != nil {
		return fmt.Errorf("deleting expired provider logouts: %w", err)
	}

	return nil
}
